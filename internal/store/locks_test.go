// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func testLock(target, id string) Lock {
	return Lock{
		Target:        target,
		ID:            id,
		User:          "alice",
		Hostname:      "laptop",
		PID:           4242,
		Command:       "discover",
		EngineVersion: "0.1.0",
		AcquiredAt:    testTime,
	}
}

func TestLockLifecycle(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	if _, err := s.LockHolder(ctx, "web-07"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LockHolder on a free target: err = %v, want ErrNotFound", err)
	}

	first := testLock("web-07", "lock-a")
	got, ok, err := s.TryLock(ctx, first)
	if err != nil || !ok {
		t.Fatalf("TryLock on a free target = %v, %v; want acquired", ok, err)
	}
	if diff := cmp.Diff(first, got); diff != "" {
		t.Errorf("acquired lock (-want +got):\n%s", diff)
	}

	// A lock needs no target row: web-07 was never put in the targets table.
	holder, err := s.LockHolder(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(first, holder); diff != "" {
		t.Errorf("stored lock (-want +got):\n%s", diff)
	}

	second := testLock("web-07", "lock-b")
	second.User = "other"
	cur, ok, err := s.TryLock(ctx, second)
	if err != nil || ok {
		t.Fatalf("TryLock on a locked target = %v, %v; want refused", ok, err)
	}
	if diff := cmp.Diff(first, cur); diff != "" {
		t.Errorf("holder returned on refusal (-want +got):\n%s", diff)
	}

	// Another target is independent.
	if _, ok, err := s.TryLock(ctx, testLock("db-01", "lock-c")); err != nil || !ok {
		t.Errorf("TryLock on another target = %v, %v; want acquired", ok, err)
	}

	// Releasing with the wrong ID leaves the lock.
	if ok, err := s.ReleaseLock(ctx, "web-07", "lock-b"); err != nil || ok {
		t.Errorf("ReleaseLock with another holder's ID = %v, %v; want false", ok, err)
	}
	if ok, err := s.ReleaseLock(ctx, "web-07", "lock-a"); err != nil || !ok {
		t.Errorf("ReleaseLock = %v, %v; want true", ok, err)
	}
	if ok, err := s.ReleaseLock(ctx, "web-07", "lock-a"); err != nil || ok {
		t.Errorf("second ReleaseLock = %v, %v; want false", ok, err)
	}
	if _, ok, err := s.TryLock(ctx, second); err != nil || !ok {
		t.Errorf("TryLock after release = %v, %v; want acquired", ok, err)
	}
}

func TestLockTimeIsMilliseconds(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	l := testLock("web-07", "lock-a")
	l.AcquiredAt = time.Date(2026, 11, 4, 9, 12, 31, 123456789, time.FixedZone("x", 3600))
	got, _, err := s.TryLock(ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 4, 8, 12, 31, 123000000, time.UTC)
	if !got.AcquiredAt.Equal(want) {
		t.Errorf("returned AcquiredAt = %v, want %v", got.AcquiredAt, want)
	}
	held, err := s.LockHolder(ctx, "web-07")
	if err != nil || !held.AcquiredAt.Equal(want) {
		t.Errorf("stored AcquiredAt = %v, %v; want %v", held.AcquiredAt, err, want)
	}
}

func TestTakeOverLock(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if _, _, err := s.TryLock(ctx, testLock("web-07", "lock-a")); err != nil {
		t.Fatal(err)
	}

	mine := testLock("web-07", "lock-b")
	mine.PID = 99
	if ok, err := s.TakeOverLock(ctx, "lock-zzz", mine); err != nil || ok {
		t.Fatalf("TakeOverLock of a lock that is not there = %v, %v; want false", ok, err)
	}
	if ok, err := s.TakeOverLock(ctx, "lock-a", mine); err != nil || !ok {
		t.Fatalf("TakeOverLock = %v, %v; want true", ok, err)
	}
	held, err := s.LockHolder(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(mine, held); diff != "" {
		t.Errorf("lock after takeover (-want +got):\n%s", diff)
	}
	// The old ID no longer matches.
	if ok, err := s.TakeOverLock(ctx, "lock-a", testLock("web-07", "lock-c")); err != nil || ok {
		t.Errorf("second TakeOverLock of the old lock = %v, %v; want false", ok, err)
	}
	// Nor does a takeover create a lock where there is none.
	if ok, err := s.TakeOverLock(ctx, "lock-x", testLock("db-01", "lock-d")); err != nil || ok {
		t.Errorf("TakeOverLock on a free target = %v, %v; want false", ok, err)
	}
	if _, err := s.LockHolder(ctx, "db-01"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a failed takeover created a lock: err = %v", err)
	}
}

func TestRemoveLock(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if _, err := s.RemoveLock(ctx, "web-07"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveLock on a free target: err = %v, want ErrNotFound", err)
	}
	l := testLock("web-07", "lock-a")
	if _, _, err := s.TryLock(ctx, l); err != nil {
		t.Fatal(err)
	}
	got, err := s.RemoveLock(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(l, got); diff != "" {
		t.Errorf("removed lock (-want +got):\n%s", diff)
	}
	if _, err := s.LockHolder(ctx, "web-07"); !errors.Is(err, ErrNotFound) {
		t.Errorf("lock still there after RemoveLock: err = %v", err)
	}
}

func TestLockRefusesInvalid(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	tests := map[string]func(*Lock){
		"no target":  func(l *Lock) { l.Target = "" },
		"no id":      func(l *Lock) { l.ID = "" },
		"no host":    func(l *Lock) { l.Hostname = "" },
		"no command": func(l *Lock) { l.Command = "" },
		"no time":    func(l *Lock) { l.AcquiredAt = time.Time{} },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			l := testLock("web-07", "lock-a")
			mutate(&l)
			if _, _, err := s.TryLock(ctx, l); !errors.Is(err, ErrInvalid) {
				t.Errorf("TryLock err = %v, want ErrInvalid", err)
			}
			if _, err := s.TakeOverLock(ctx, "lock-x", l); !errors.Is(err, ErrInvalid) {
				t.Errorf("TakeOverLock err = %v, want ErrInvalid", err)
			}
		})
	}
}

// TestTryLockRaceTwoHandles has two handles on one file, as two processes
// would be, race for the same free locks: for each target exactly one
// caller wins.
func TestTryLockRaceTwoHandles(t *testing.T) {
	ctx := context.Background()
	a, keys := newTestStoreAt(t)
	b, err := Open(ctx, a.Path(), keys)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()

	const targets, callers = 20, 4
	var (
		mu   sync.Mutex
		wins = map[string]int{}
		wg   sync.WaitGroup
	)
	errs := make(chan error, targets*callers)
	for i := range targets {
		target := fmt.Sprintf("host-%02d", i)
		for c := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s := a
				if c%2 == 1 {
					s = b
				}
				_, ok, err := s.TryLock(ctx, testLock(target, fmt.Sprintf("lock-%s-%d", target, c)))
				if err != nil {
					errs <- err
					return
				}
				if ok {
					mu.Lock()
					wins[target]++
					mu.Unlock()
				}
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	for i := range targets {
		target := fmt.Sprintf("host-%02d", i)
		if wins[target] != 1 {
			t.Errorf("%s: %d callers acquired the lock, want exactly 1", target, wins[target])
		}
	}
}

// TestTakeOverRace has callers that all found the same lock stale try to
// take it over: exactly one succeeds.
func TestTakeOverRace(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if _, _, err := s.TryLock(ctx, testLock("web-07", "lock-old")); err != nil {
		t.Fatal(err)
	}
	const callers = 8
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		won  int
		errs = make(chan error, callers)
	)
	for c := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.TakeOverLock(ctx, "lock-old", testLock("web-07", fmt.Sprintf("lock-new-%d", c)))
			if err != nil {
				errs <- err
				return
			}
			if ok {
				mu.Lock()
				won++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if won != 1 {
		t.Errorf("%d callers took the lock over, want exactly 1", won)
	}
}

func TestLockIdentityRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	l := testLock("web-07", "lock-a")
	l.ProcStart, l.BootID, l.PIDNamespace = 987654, "b00t", "4026531836"
	if _, ok, err := s.TryLock(ctx, l); err != nil || !ok {
		t.Fatalf("TryLock = %v, %v", ok, err)
	}
	got, err := s.LockHolder(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if got.ProcStart != 987654 || got.BootID != "b00t" || got.PIDNamespace != "4026531836" || !got.HasIdentity() {
		t.Errorf("stored lock = %+v, want the identity back", got)
	}
	next := testLock("web-07", "lock-b")
	next.ProcStart, next.BootID, next.PIDNamespace = 5, "b00t", "7"
	if ok, err := s.TakeOverLock(ctx, "lock-a", next); err != nil || !ok {
		t.Fatalf("TakeOverLock = %v, %v", ok, err)
	}
	got, _ = s.LockHolder(ctx, "web-07")
	if got.ProcStart != 5 || got.PIDNamespace != "7" {
		t.Errorf("after take over: %+v", got)
	}
}

// TestLockWithoutIdentity: a lock written before the identity was
// recorded, or by a holder that could not read it, has none.
func TestLockWithoutIdentity(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if _, ok, err := s.TryLock(ctx, testLock("web-07", "lock-a")); err != nil || !ok {
		t.Fatalf("TryLock = %v, %v", ok, err)
	}
	got, err := s.LockHolder(ctx, "web-07")
	if err != nil || got.HasIdentity() || got.ProcStart != 0 || got.BootID != "" || got.PIDNamespace != "" {
		t.Errorf("stored lock = %+v, %v; want no identity", got, err)
	}
}

func TestLockOSLockedRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	l := testLock("web-07", "lock-a")
	l.OSLocked = true
	if _, ok, err := s.TryLock(ctx, l); err != nil || !ok {
		t.Fatalf("TryLock = %v, %v", ok, err)
	}
	if got, err := s.LockHolder(ctx, "web-07"); err != nil || !got.OSLocked {
		t.Fatalf("stored lock = %+v, %v; want OSLocked", got, err)
	}
	// A takeover by a holder without one clears it, and the other way.
	next := testLock("web-07", "lock-b")
	if ok, err := s.TakeOverLock(ctx, "lock-a", next); err != nil || !ok {
		t.Fatalf("TakeOverLock = %v, %v", ok, err)
	}
	if got, _ := s.LockHolder(ctx, "web-07"); got.OSLocked {
		t.Errorf("after a takeover by a holder without one: %+v", got)
	}
	last := testLock("web-07", "lock-c")
	last.OSLocked = true
	if ok, err := s.TakeOverLock(ctx, "lock-b", last); err != nil || !ok {
		t.Fatalf("TakeOverLock = %v, %v", ok, err)
	}
	if got, _ := s.LockHolder(ctx, "web-07"); !got.OSLocked {
		t.Errorf("after a takeover by a holder with one: %+v", got)
	}
}

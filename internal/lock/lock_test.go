// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lock

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/store"
)

// newStores creates a store in a temporary directory and opens a second
// handle on the same file, as a second process would.
func newStores(t testing.TB) (a, b *store.Store) {
	t.Helper()
	ctx := context.Background()
	keyPath := filepath.Join(t.TempDir(), "key")
	if err := crypto.GenerateKeyFile(ctx, keyPath); err != nil {
		t.Fatalf("GenerateKeyFile: %v", err)
	}
	keys := store.Keys{Provider: crypto.KeyFileProvider{Path: keyPath}}
	a, err := store.Create(ctx, filepath.Join(t.TempDir(), "lemano", "lemano.db"), keys)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	b, err = store.Open(ctx, a.Path(), keys)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })
	return a, b
}

// syncBuffer is a bytes.Buffer that several goroutines may write.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// deadPID starts a process, waits for it to exit and returns its ID, which
// then belongs to no process.
func deadPID(t testing.TB) int {
	t.Helper()
	// The test binary exits at once when no test matches.
	cmd := exec.Command(os.Args[0], "-test.run=^$") //nolint:gosec // G204: runs the test binary itself
	if err := cmd.Run(); err != nil {
		t.Fatalf("run a short-lived process: %v", err)
	}
	return cmd.Process.Pid
}

// otherHost is a host name that is not this machine's.
const otherHost = "some-other-host"

func TestAcquireAndRelease(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := New(a, Options{EngineVersion: "0.1.0", Hostname: "laptop", User: "alice"})

	before := time.Now().Add(-time.Second)
	lk, err := l.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	h := lk.Holder()
	if !strings.HasPrefix(h.ID, "lock-") || len(h.ID) != len("lock-")+36 {
		t.Errorf("Holder.ID = %q, want lock-<uuid>", h.ID)
	}
	want := Holder{
		ID: h.ID, User: "alice", Hostname: "laptop", PID: os.Getpid(), Command: "discover",
		EngineVersion: "0.1.0", AcquiredAt: h.AcquiredAt,
	}
	if diff := cmp.Diff(want, h); diff != "" {
		t.Errorf("Holder (-want +got):\n%s", diff)
	}
	if h.AcquiredAt.Before(before) || h.AcquiredAt.After(time.Now()) {
		t.Errorf("AcquiredAt = %v, want about now", h.AcquiredAt)
	}

	stored, err := a.LockHolder(ctx, "web-07")
	if err != nil || stored.ID != h.ID || !stored.AcquiredAt.Equal(h.AcquiredAt) {
		t.Errorf("stored lock = %+v, %v; want the holder returned by Acquire", stored, err)
	}

	if err := lk.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := lk.Release(ctx); err != nil {
		t.Errorf("second Release: %v", err)
	}
	if _, err := a.LockHolder(ctx, "web-07"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("lock still stored after Release: err = %v", err)
	}
	// And the target can be locked again.
	again, err := l.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire after Release: %v", err)
	}
	_ = again.Release(ctx)
}

func TestAcquireDefaults(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	lk, err := New(a, Options{}).Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire with zero Options: %v", err)
	}
	host, _ := os.Hostname()
	if h := lk.Holder(); h.Hostname != host || h.User == "" || h.PID != os.Getpid() {
		t.Errorf("Holder = %+v, want this host (%q), a user and this PID", h, host)
	}
}

func TestAcquireRefusesEmpty(t *testing.T) {
	a, _ := newStores(t)
	l := New(a, Options{})
	for _, tt := range []struct{ target, command string }{{"", "discover"}, {"web-07", ""}} {
		if _, err := l.Acquire(context.Background(), tt.target, tt.command); err == nil {
			t.Errorf("Acquire(%q, %q) succeeded", tt.target, tt.command)
		}
	}
}

func TestAcquireCancelled(t *testing.T) {
	a, _ := newStores(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := New(a, Options{}).Acquire(ctx, "web-07", "discover"); !errors.Is(err, context.Canceled) {
		t.Errorf("Acquire with a cancelled context: err = %v, want context.Canceled", err)
	}
}

func TestSecondAcquireFailsAtOnce(t *testing.T) {
	ctx := context.Background()
	a, b := newStores(t)
	first := New(a, Options{EngineVersion: "0.1.0", User: "alice"})
	second := New(b, Options{User: "other"})

	lk, err := first.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lk.Release(ctx) }()

	start := time.Now()
	got, err := second.Acquire(ctx, "web-07", "apply")
	if d := time.Since(start); d > time.Second {
		t.Errorf("the refused Acquire took %v, want it to fail at once", d)
	}
	if got != nil {
		t.Errorf("the refused Acquire returned a lock: %v", got.Holder())
	}
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("err = %v, want it to wrap ErrHeld", err)
	}
	var held *HeldError
	if !errors.As(err, &held) {
		t.Fatalf("err = %T, want a *HeldError", err)
	}
	if held.Target != "web-07" {
		t.Errorf("HeldError.Target = %q", held.Target)
	}
	if diff := cmp.Diff(lk.Holder(), held.Holder); diff != "" {
		t.Errorf("HeldError.Holder is not the holder (-want +got):\n%s", diff)
	}
	for _, part := range []string{"web-07", "alice", fmt.Sprint(os.Getpid()), "discover", lk.Holder().ID} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not mention %q", err, part)
		}
	}
	if errors.Is(err, ErrNotLocked) {
		t.Error("a HeldError matches ErrNotLocked")
	}
}

func TestDifferentTargetsDoNotBlock(t *testing.T) {
	ctx := context.Background()
	a, b := newStores(t)
	one, err := New(a, Options{}).Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	two, err := New(b, Options{}).Acquire(ctx, "db-01", "discover")
	if err != nil {
		t.Fatalf("the second target was blocked by the first: %v", err)
	}
	_ = one.Release(ctx)
	_ = two.Release(ctx)
}

// TestConcurrentAcquire makes goroutines on two store handles of one file
// race for the same targets: for each exactly one wins and every other
// gets a HeldError naming the winner.
func TestConcurrentAcquire(t *testing.T) {
	ctx := context.Background()
	a, b := newStores(t)
	lockers := []Locker{New(a, Options{}), New(b, Options{})}

	const targets, callers = 15, 6
	type result struct {
		lock Lock
		err  error
	}
	results := make([][]result, targets)
	var wg sync.WaitGroup
	for i := range targets {
		results[i] = make([]result, callers)
		for c := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lk, err := lockers[c%2].Acquire(ctx, fmt.Sprintf("host-%02d", i), "discover")
				results[i][c] = result{lk, err}
			}()
		}
	}
	wg.Wait()

	for i := range targets {
		var winner Lock
		wins := 0
		for _, r := range results[i] {
			if r.err == nil {
				wins++
				winner = r.lock
			}
		}
		if wins != 1 {
			t.Errorf("host-%02d: %d callers acquired the lock, want exactly 1", i, wins)
			continue
		}
		for _, r := range results[i] {
			if r.err == nil {
				continue
			}
			var held *HeldError
			if !errors.Is(r.err, ErrHeld) || !errors.As(r.err, &held) {
				t.Errorf("host-%02d: loser's error = %v, want a HeldError", i, r.err)
				continue
			}
			if held.Holder.ID != winner.Holder().ID {
				t.Errorf("host-%02d: loser was told %s holds the lock, the winner is %s",
					i, held.Holder.ID, winner.Holder().ID)
			}
		}
		_ = winner.Release(ctx)
	}
}

func TestConcurrentAcquireDifferentTargets(t *testing.T) {
	ctx := context.Background()
	a, b := newStores(t)
	lockers := []Locker{New(a, Options{}), New(b, Options{})}
	const targets = 12
	errs := make(chan error, targets)
	var wg sync.WaitGroup
	for i := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := lockers[i%2].Acquire(ctx, fmt.Sprintf("host-%02d", i), "discover")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("Acquire on a distinct target: %v", err)
		}
	}
}

// insertLock stores a lock as another process would have left it.
func insertLock(t testing.TB, s *store.Store, target, id, host string, pid int, acquired time.Time) {
	t.Helper()
	_, ok, err := s.TryLock(context.Background(), store.Lock{
		Target: target, ID: id, User: "ghost", Hostname: host, PID: pid,
		Command: "discover", EngineVersion: "0.0.1", AcquiredAt: acquired,
	})
	if err != nil || !ok {
		t.Fatalf("insert lock: acquired %v, err %v", ok, err)
	}
}

func TestStaleLockOfDeadProcessIsTakenOver(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	host, err := os.Hostname()
	if err != nil {
		t.Skipf("no host name: %v", err)
	}
	logs := &syncBuffer{}
	l := New(a, Options{
		Logger:        slog.New(slog.NewTextHandler(logs, nil)),
		EngineVersion: "0.1.0",
	})

	tests := map[string]int{
		"a process that ran and exited": deadPID(t),
		// Linux caps process IDs at 2^22; no system gives out this one.
		"an ID no system gives out": 1 << 30,
	}
	for name, pid := range tests {
		t.Run(name, func(t *testing.T) {
			target := "web-" + fmt.Sprint(pid)
			insertLock(t, a, target, "lock-dead", host, pid, time.Now().Add(-time.Hour))

			lk, err := l.Acquire(ctx, target, "discover")
			if err != nil {
				t.Fatalf("Acquire over a stale lock: %v", err)
			}
			if lk.Holder().ID == "lock-dead" || lk.Holder().PID != os.Getpid() {
				t.Errorf("Holder = %+v, want a new lock of this process", lk.Holder())
			}
			stored, err := a.LockHolder(ctx, target)
			if err != nil || stored.ID != lk.Holder().ID {
				t.Errorf("stored lock = %+v, %v; want the new lock", stored, err)
			}
			out := logs.String()
			for _, part := range []string{
				"level=WARN", "took over a stale lock", "target=" + target,
				"previous_lock=lock-dead", "previous_user=ghost", fmt.Sprintf("previous_pid=%d", pid),
				"lock=" + lk.Holder().ID,
			} {
				if !strings.Contains(out, part) {
					t.Errorf("log does not contain %q:\n%s", part, out)
				}
			}
			_ = lk.Release(ctx)
		})
	}
}

func TestLockOfAnotherHostIsNeverTakenOver(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	logs := &syncBuffer{}
	l := New(a, Options{Logger: slog.New(slog.NewTextHandler(logs, nil))})

	// The process ID is certainly dead here, but it means nothing on
	// another host.
	insertLock(t, a, "web-07", "lock-remote", otherHost, deadPID(t), time.Now().Add(-time.Hour))
	_, err := l.Acquire(ctx, "web-07", "discover")
	var held *HeldError
	if !errors.As(err, &held) || held.Holder.ID != "lock-remote" {
		t.Fatalf("Acquire over another host's lock: err = %v, want a HeldError for lock-remote", err)
	}
	if got, err := a.LockHolder(ctx, "web-07"); err != nil || got.ID != "lock-remote" {
		t.Errorf("the other host's lock was changed: %+v, %v", got, err)
	}
	if strings.Contains(logs.String(), "took over") {
		t.Errorf("a takeover was logged:\n%s", logs.String())
	}
}

func TestLockOfLiveProcessIsNeverTakenOver(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	host, _ := os.Hostname()
	// This test process is alive, and started before the lock was taken.
	insertLock(t, a, "web-07", "lock-live", host, os.Getpid(), time.Now())
	_, err := New(a, Options{}).Acquire(ctx, "web-07", "discover")
	var held *HeldError
	if !errors.As(err, &held) || held.Holder.ID != "lock-live" {
		t.Fatalf("Acquire over a live holder's lock: err = %v, want a HeldError for lock-live", err)
	}
}

// TestUnsureIsNotStale checks that Acquire leaves a lock alone when the
// liveness check cannot say the process is gone, on any platform.
func TestUnsureIsNotStale(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := newLocker(a, Options{Hostname: "laptop"})
	l.holderState = func(store.Lock, identity) verdict { return holderAlive }
	insertLock(t, a, "web-07", "lock-unsure", "laptop", 1<<30, time.Now().Add(-time.Hour))
	if _, err := l.Acquire(ctx, "web-07", "discover"); !errors.Is(err, ErrHeld) {
		t.Errorf("err = %v, want ErrHeld", err)
	}
}

// TestHostNameDecidesSameHost uses a fixed host name and a stand-in for
// the process check.
func TestHostNameDecidesSameHost(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := newLocker(a, Options{Hostname: "laptop"})
	var asked []int
	l.holderState = func(h store.Lock, _ identity) verdict { asked = append(asked, h.PID); return holderGone }

	insertLock(t, a, "remote", "lock-r", "server", 10, time.Now())
	insertLock(t, a, "local", "lock-l", "laptop", 20, time.Now())
	if _, err := l.Acquire(ctx, "remote", "discover"); !errors.Is(err, ErrHeld) {
		t.Errorf("remote: err = %v, want ErrHeld", err)
	}
	if _, err := l.Acquire(ctx, "local", "discover"); err != nil {
		t.Errorf("local: err = %v, want the stale lock taken over", err)
	}
	if diff := cmp.Diff([]int{20}, asked); diff != "" {
		t.Errorf("processes checked (-want +got):\n%s", diff)
	}
}

// TestConcurrentTakeOver has callers on two handles find one stale lock at
// the same time: exactly one takes it over.
func TestConcurrentTakeOver(t *testing.T) {
	ctx := context.Background()
	a, b := newStores(t)
	host, _ := os.Hostname()
	pid := deadPID(t)
	lockers := []Locker{New(a, Options{}), New(b, Options{})}

	const rounds, callers = 10, 6
	for round := range rounds {
		target := fmt.Sprintf("web-%02d", round)
		insertLock(t, a, target, "lock-dead", host, pid, time.Now().Add(-time.Hour))
		var (
			wg   sync.WaitGroup
			mu   sync.Mutex
			wins []Lock
			lost int
		)
		for c := range callers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				lk, err := lockers[c%2].Acquire(ctx, target, "discover")
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					wins = append(wins, lk)
				case errors.Is(err, ErrHeld):
					lost++
				default:
					t.Errorf("round %d: Acquire: %v", round, err)
				}
			}()
		}
		wg.Wait()
		if len(wins) != 1 || lost != callers-1 {
			t.Errorf("round %d: %d winners and %d refused, want 1 and %d", round, len(wins), lost, callers-1)
		}
	}
}

func TestForceUnlock(t *testing.T) {
	ctx := context.Background()
	a, b := newStores(t)
	logs := &syncBuffer{}
	l := New(a, Options{Logger: slog.New(slog.NewTextHandler(logs, nil))})

	if _, err := l.ForceUnlock(ctx, "web-07"); !errors.Is(err, ErrNotLocked) {
		t.Fatalf("ForceUnlock on a free target: err = %v, want ErrNotLocked", err)
	}

	insertLock(t, a, "web-07", "lock-remote", otherHost, 31337, time.Now())
	removed, err := l.ForceUnlock(ctx, "web-07")
	if err != nil {
		t.Fatalf("ForceUnlock: %v", err)
	}
	if removed.ID != "lock-remote" || removed.Hostname != otherHost || removed.PID != 31337 ||
		removed.User != "ghost" || removed.Command != "discover" || removed.EngineVersion != "0.0.1" {
		t.Errorf("ForceUnlock returned %+v, want the holder it removed", removed)
	}
	if !strings.Contains(logs.String(), "force-unlocked") || !strings.Contains(logs.String(), "lock-remote") {
		t.Errorf("no force-unlock in the log:\n%s", logs.String())
	}
	// It frees the lock for anyone, and a second call finds nothing.
	lk, err := New(b, Options{}).Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire after ForceUnlock: %v", err)
	}
	_ = lk.Release(ctx)
	if _, err := l.ForceUnlock(ctx, "web-07"); !errors.Is(err, ErrNotLocked) {
		t.Errorf("second ForceUnlock: err = %v, want ErrNotLocked", err)
	}
}

// TestReleaseKeepsAnotherHoldersLock covers a lock that was force-unlocked
// and taken again: the first holder's Release must not free the new one.
func TestReleaseKeepsAnotherHoldersLock(t *testing.T) {
	ctx := context.Background()
	a, b := newStores(t)
	old, err := New(a, Options{}).Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(b, Options{}).ForceUnlock(ctx, "web-07"); err != nil {
		t.Fatal(err)
	}
	fresh, err := New(b, Options{}).Acquire(ctx, "web-07", "apply")
	if err != nil {
		t.Fatal(err)
	}

	if err := old.Release(ctx); err != nil {
		t.Fatalf("Release of a lock that was force-unlocked: %v", err)
	}
	got, err := a.LockHolder(ctx, "web-07")
	if err != nil || got.ID != fresh.Holder().ID {
		t.Fatalf("lock after the old holder released = %+v, %v; want the new holder's", got, err)
	}
	if err := fresh.Release(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := a.LockHolder(ctx, "web-07"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("lock still there after its holder released: %v", err)
	}
}

func TestReleaseConcurrently(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	lk, err := New(a, Options{}).Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := lk.Release(ctx); err != nil {
				t.Errorf("Release: %v", err)
			}
		}()
	}
	wg.Wait()
	if _, err := a.LockHolder(ctx, "web-07"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("lock still there: %v", err)
	}
}

func TestReleaseFailureCanBeRetried(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	lk, err := New(a, Options{}).Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := lk.Release(cancelled); err == nil {
		t.Fatal("Release with a cancelled context succeeded")
	}
	if err := lk.Release(ctx); err != nil {
		t.Fatalf("Release retried: %v", err)
	}
	if _, err := a.LockHolder(ctx, "web-07"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("lock still there after the retry: %v", err)
	}
}

func TestHeldErrorMatchesOnlyErrHeld(t *testing.T) {
	err := error(&HeldError{Target: "web-07", Holder: Holder{ID: "lock-x", User: "alice", Hostname: "laptop", PID: 7, Command: "discover"}})
	wrapped := fmt.Errorf("discover web-07: %w", err)
	if !errors.Is(wrapped, ErrHeld) {
		t.Error("a wrapped HeldError does not match ErrHeld")
	}
	if errors.Is(wrapped, ErrNotLocked) {
		t.Error("a HeldError matches ErrNotLocked")
	}
	var held *HeldError
	if !errors.As(wrapped, &held) || held.Holder.PID != 7 {
		t.Errorf("errors.As on a wrapped HeldError = %v", held)
	}
}

// TestAcquireRecordsIdentity checks that the lock row carries the identity
// of the process that took it where the system gives one.
func TestAcquireRecordsIdentity(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := newLocker(a, Options{Hostname: "laptop"})
	l.self = identity{procStart: 777, bootID: "boot", pidNS: "4026531836"}
	lk, err := l.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.LockHolder(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if got.ProcStart != 777 || got.BootID != "boot" || got.PIDNamespace != "4026531836" {
		t.Errorf("stored identity = %d %q %q", got.ProcStart, got.BootID, got.PIDNamespace)
	}
	_ = lk.Release(ctx)

	// Where the identity is unknown, nothing is recorded.
	l.self = identity{}
	if _, err := l.Acquire(ctx, "web-08", "discover"); err != nil {
		t.Fatal(err)
	}
	got, err = a.LockHolder(ctx, "web-08")
	if err != nil || got.HasIdentity() || got.ProcStart != 0 {
		t.Errorf("stored lock = %+v, %v; want no identity", got, err)
	}
}

// TestRestartedHolderIsTakenOver: a process with the holder's ID that
// started later does not keep the lock, however soon it started.
func TestRestartedHolderIsTakenOver(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := newLocker(a, Options{Hostname: "laptop"})
	l.self = identity{procStart: 900, bootID: "boot", pidNS: "ns"}
	l.holderState = func(h store.Lock, self identity) verdict {
		if h.ProcStart != self.procStart {
			return holderGone
		}
		return holderAlive
	}
	_, ok, err := a.TryLock(ctx, store.Lock{
		Target: "web-07", ID: "lock-old", User: "ghost", Hostname: "laptop", PID: 1,
		Command: "discover", AcquiredAt: time.Now(),
		ProcStart: 100, BootID: "boot", PIDNamespace: "ns",
	})
	if err != nil || !ok {
		t.Fatalf("insert lock: %v, %v", ok, err)
	}
	lk, err := l.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire over a restarted holder's lock: %v", err)
	}
	_ = lk.Release(ctx)
}

// TestLockOfAnotherPIDNamespaceIsNeverTakenOver: the error says why.
func TestLockOfAnotherPIDNamespaceIsNeverTakenOver(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := newLocker(a, Options{Hostname: "laptop"})
	l.holderState = func(store.Lock, identity) verdict { return holderElsewhere }
	insertLock(t, a, "web-07", "lock-ns", "laptop", 1, time.Now())
	_, err := l.Acquire(ctx, "web-07", "discover")
	var held *HeldError
	if !errors.As(err, &held) || !held.OtherPIDNamespace {
		t.Fatalf("err = %v, want a HeldError for another PID namespace", err)
	}
	if !strings.Contains(err.Error(), "PID namespace") {
		t.Errorf("message %q does not name the namespace", err)
	}
	if got, err := a.LockHolder(ctx, "web-07"); err != nil || got.ID != "lock-ns" {
		t.Errorf("the lock was changed: %+v, %v", got, err)
	}
	// A plain held lock is not blamed on a namespace.
	l.holderState = func(store.Lock, identity) verdict { return holderAlive }
	_, err = l.Acquire(ctx, "web-07", "discover")
	if !errors.As(err, &held) || held.OtherPIDNamespace {
		t.Errorf("err = %v, want a plain HeldError", err)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// TestReadersDuringWrites runs readers in a loop while a writer appends
// generations, and checks that no read fails or goes backwards.
func TestReadersDuringWrites(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	const writes = 40

	done := make(chan struct{})
	errs := make(chan error, 16)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		for i := range writes {
			if _, err := s.PutObject(ctx, json.RawMessage(fmt.Sprintf(`{"kind":"Package","id":"p%d"}`, i))); err != nil {
				errs <- fmt.Errorf("PutObject: %w", err)
				return
			}
			if _, err := s.AppendGeneration(ctx, testGeneration("web-07", fmt.Sprintf("h%d", i), nil), nil); err != nil {
				errs <- fmt.Errorf("AppendGeneration %d: %w", i, err)
				return
			}
		}
	}()
	for r := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			last := int64(-1)
			for {
				select {
				case <-done:
					return
				default:
				}
				g, err := s.LatestGeneration(ctx, "web-07")
				switch {
				case errors.Is(err, ErrNotFound):
				case err != nil:
					errs <- fmt.Errorf("reader %d: LatestGeneration: %w", r, err)
					return
				case g.Seq < last:
					errs <- fmt.Errorf("reader %d: latest went back from %d to %d", r, last, g.Seq)
					return
				default:
					last = g.Seq
				}
				if _, err := s.History(ctx, "web-07"); err != nil {
					errs <- fmt.Errorf("reader %d: History: %w", r, err)
					return
				}
				rep, err := s.Verify(ctx, "web-07")
				if err != nil {
					errs <- fmt.Errorf("reader %d: Verify: %w", r, err)
					return
				}
				if !rep.OK() {
					errs <- fmt.Errorf("reader %d: chain broke during writes: %s", r, rep.Break)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if h, err := s.History(ctx, "web-07"); err != nil || len(h) != writes {
		t.Errorf("history has %d generations, %v; want %d", len(h), err, writes)
	}
}

// TestTwoHandlesOneFile opens one store twice, as two processes would,
// and writes through both at once: to one target, where the store must
// still number the generations without a gap or a duplicate, and to two
// others.
func TestTwoHandlesOneFile(t *testing.T) {
	ctx := context.Background()
	a, keys := newTestStoreAt(t)
	b, err := Open(ctx, a.Path(), keys)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	defer func() { _ = b.Close() }()
	for _, name := range []string{"shared", "only-a", "only-b"} {
		putTestTarget(t, a, name)
	}

	const each = 20
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	write := func(s *Store, target, label string) {
		defer wg.Done()
		for i := range each {
			if _, err := s.AppendGeneration(ctx, testGeneration(target, fmt.Sprintf("%s-%d", label, i), nil), nil); err != nil {
				errs <- fmt.Errorf("%s: AppendGeneration %d to %s: %w", label, i, target, err)
				return
			}
			p := testPass(target, PassUnchanged, testTime.Add(time.Duration(i)*time.Minute))
			if err := s.RecordPass(ctx, p); err != nil {
				errs <- fmt.Errorf("%s: RecordPass %d: %w", label, i, err)
				return
			}
		}
	}
	wg.Add(4)
	go write(a, "shared", "a")
	go write(b, "shared", "b")
	go write(a, "only-a", "a")
	go write(b, "only-b", "b")
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	for target, want := range map[string]int{"shared": 2 * each, "only-a": each, "only-b": each} {
		for _, s := range []*Store{a, b} {
			r, err := s.Verify(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			if !r.OK() || r.Generations != want {
				t.Errorf("%s: %d generations, break %v; want %d and none", target, r.Generations, r.Break, want)
			}
			passes, err := s.Passes(ctx, target, time.Time{})
			if err != nil || len(passes) != want {
				t.Errorf("%s: %d passes, %v; want %d", target, len(passes), err, want)
			}
		}
	}
}

// TestReadWhileWriteTransactionOpen holds a write transaction open in one
// handle and reads through another: with the write-ahead log the read
// neither waits nor sees the uncommitted write.
func TestReadWhileWriteTransactionOpen(t *testing.T) {
	ctx := context.Background()
	a, keys := newTestStoreAt(t)
	putTestTarget(t, a, "web-07")
	mustAppend(t, a, testGeneration("web-07", "web-07", nil))
	b, err := Open(ctx, a.Path(), keys)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()

	tx, err := a.writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rollback(tx)
	if _, err := tx.ExecContext(ctx, "INSERT INTO targets (name, spec, created_at, updated_at) VALUES ('db-01', '{}', 0, 0)"); err != nil {
		t.Fatal(err)
	}

	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	start := time.Now()
	if _, err := b.LatestGeneration(rctx, "web-07"); err != nil {
		t.Fatalf("read during an open write transaction: %v", err)
	}
	if _, err := b.Target(rctx, "db-01"); !errors.Is(err, ErrNotFound) {
		t.Errorf("uncommitted target visible to another handle: err = %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("reads took %v while a write transaction was open", d)
	}
}

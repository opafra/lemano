// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package lock

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/store"
)

// The helper environment: a test process started with these set holds a
// lock until its standard input closes, and says "held" once it does.
const (
	helperFile  = "LEMANO_LOCK_TEST_FILE"  // hold the operating system lock on this file
	helperStore = "LEMANO_LOCK_TEST_STORE" // hold the lock of target "web-07" in this store...
	helperKey   = "LEMANO_LOCK_TEST_KEY"   // ...opened with this key file
)

// TestHelperHoldsALock is not a test: it is the process the tests below
// start to hold a lock, and ends at once when they do not.
func TestHelperHoldsALock(t *testing.T) {
	ctx := context.Background()
	switch {
	case os.Getenv(helperFile) != "":
		lk, ok, err := takeOSLock(os.Getenv(helperFile))
		if err != nil || !ok {
			t.Fatalf("take the lock: %v, %v", ok, err)
		}
		defer lk.release()
	case os.Getenv(helperStore) != "":
		s, err := store.Open(ctx, os.Getenv(helperStore), store.Keys{Provider: crypto.KeyFileProvider{Path: os.Getenv(helperKey)}})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		if _, err := New(s, Options{}).Acquire(ctx, "web-07", "discover"); err != nil {
			t.Fatalf("acquire: %v", err)
		}
	default:
		return
	}
	_, _ = os.Stdout.WriteString("held\n")
	_, _ = io.Copy(io.Discard, os.Stdin)
}

// holder is a process started to hold a lock; kill ends it.
type holder struct{ cmd *exec.Cmd }

// startHolder starts the test binary as a holder, with env set, and waits
// until it says it holds the lock. name is the program and args its
// arguments: the test binary itself, or a wrapper that runs it.
func startHolder(t *testing.T, env []string, wrap ...string) *holder {
	t.Helper()
	args := append(append([]string{}, wrap...), os.Args[0], "-test.run=^TestHelperHoldsALock$")
	cmd := exec.Command(args[0], args[1:]...) //nolint:gosec // G204: runs the test binary itself, perhaps through unshare
	cmd.Env = append(os.Environ(), env...)
	cmd.Stderr = os.Stderr
	if _, err := cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the holder: %v", err)
	}
	h := &holder{cmd: cmd}
	t.Cleanup(h.kill)
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "held" {
		t.Fatalf("the holder did not take the lock: %q, %v", line, err)
	}
	return h
}

// kill ends the holder as a crash does, and waits for it.
func (h *holder) kill() {
	if h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
		_ = h.cmd.Wait()
	}
}

func TestOSLockExcludesAnotherDescriptor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locks", "a.lock")
	first, ok, err := takeOSLock(path)
	if err != nil || !ok {
		t.Fatalf("first take = %v, %v", ok, err)
	}
	// Another descriptor of the same file is another open file description,
	// which the lock excludes even inside one process.
	if second, ok, err := takeOSLock(path); err != nil || ok {
		second.release()
		t.Fatalf("second take = %v, %v; want it refused without an error", ok, err)
	}
	first.release()
	first.release()
	again, ok, err := takeOSLock(path)
	if err != nil || !ok {
		t.Fatalf("take after release = %v, %v", ok, err)
	}
	again.release()
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("lock file = %v, %v; want mode 0600", fi, err)
	}
}

// rowOfALiveProcess stores a lock whose process ID, host and namespace say
// the holder is this very process, alive, and that its holder took the
// operating system lock.
func rowOfALiveProcess(t *testing.T, s *store.Store, target, host string) {
	t.Helper()
	self := selfIdentity()
	_, ok, err := s.TryLock(context.Background(), store.Lock{
		Target: target, ID: "lock-owner", User: "ghost", Hostname: host, PID: os.Getpid(),
		Command: "discover", AcquiredAt: time.Now(), OSLocked: true,
		ProcStart: self.procStart, BootID: self.bootID, PIDNamespace: self.pidNS,
	})
	if err != nil || !ok {
		t.Fatalf("insert lock: %v, %v", ok, err)
	}
}

// TestOSLockDecidesWhoIsAlive: the row says its holder is a live process,
// and by process identity it is; only the operating system lock, held by
// another process, says whether it still holds the lock. Killed, the
// holder's lock is dropped and the row is taken over.
func TestOSLockDecidesWhoIsAlive(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	logs := &syncBuffer{}
	l := newLocker(a, Options{Hostname: "laptop", Logger: slog.New(slog.NewTextHandler(logs, nil))})
	rowOfALiveProcess(t, a, "web-07", "laptop")

	h := startHolder(t, []string{helperFile + "=" + l.osLockPath("web-07")})
	// By process identity the holder is gone; its lock says otherwise.
	l.holderState = func(store.Lock, identity) verdict { return holderGone }
	_, err := l.Acquire(ctx, "web-07", "discover")
	var held *HeldError
	if !errors.As(err, &held) || held.Holder.ID != "lock-owner" {
		t.Fatalf("Acquire while the holder lives: err = %v, want a HeldError for lock-owner", err)
	}

	h.kill()
	// By process identity the holder is out of reach, as in another PID
	// namespace; with its lock dropped, it is gone all the same.
	l.holderState = func(store.Lock, identity) verdict { return holderElsewhere }
	lk, err := l.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire after the holder was killed: %v", err)
	}
	defer func() { _ = lk.Release(ctx) }()
	if !strings.Contains(logs.String(), "took over a stale lock") || !strings.Contains(logs.String(), "previous_lock=lock-owner") {
		t.Errorf("the takeover was not logged:\n%s", logs.String())
	}
	if got, err := a.LockHolder(ctx, "web-07"); err != nil || got.ID != lk.Holder().ID || !got.OSLocked {
		t.Errorf("stored lock = %+v, %v; want the new holder's, with its operating system lock", got, err)
	}
}

// A row whose holder took no operating system lock, as one written by an
// older version, is judged by process identity alone: a free lock file
// proves nothing about it.
func TestRowWithoutOSLockKeepsTheIdentityRules(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := newLocker(a, Options{Hostname: "laptop"})
	self := selfIdentity()
	if !self.known() {
		t.Skip("/proc does not give this process's identity")
	}
	_, ok, err := a.TryLock(ctx, store.Lock{
		Target: "web-07", ID: "lock-old", User: "ghost", Hostname: "laptop", PID: os.Getpid(),
		Command: "discover", AcquiredAt: time.Now(),
		ProcStart: self.procStart, BootID: self.bootID, PIDNamespace: self.pidNS,
	})
	if err != nil || !ok {
		t.Fatal(err)
	}
	if _, err := l.Acquire(ctx, "web-07", "discover"); !errors.Is(err, ErrHeld) {
		t.Errorf("Acquire over a live holder without an operating system lock: err = %v, want ErrHeld", err)
	}
}

// Held for as long as the lock is, and dropped by Release before the row.
func TestAcquireHoldsTheOSLock(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := newLocker(a, Options{Hostname: "laptop"})
	path := l.osLockPath("web-07")
	if path == "" || !strings.HasPrefix(path, filepath.Join(filepath.Dir(a.Path()), "locks")) || filepath.Dir(path) == filepath.Dir(a.Path()) {
		t.Fatalf("lock file = %q, want a file in a folder beside the store file, never the store file", path)
	}
	lk, err := l.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	if other, ok, _ := takeOSLock(path); ok {
		other.release()
		t.Fatal("the operating system lock was free while the lock was held")
	}
	if err := lk.Release(ctx); err != nil {
		t.Fatal(err)
	}
	other, ok, err := takeOSLock(path)
	if err != nil || !ok {
		t.Fatalf("the operating system lock stays after Release: %v, %v", ok, err)
	}
	other.release()
	// Two targets never share a lock.
	if l.osLockPath("web-08") == path {
		t.Error("two targets share a lock file")
	}
}

// A holder that ends without deleting its row (it was killed) leaves the
// row without a lock: the next process takes it over even where its
// process identity says it lives.
func TestCrashedHolderIsTakenOverWhateverItsIdentity(t *testing.T) {
	ctx := context.Background()
	a, b := newStores(t)
	dead, err := newLocker(a, Options{Hostname: "laptop"}).Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	dead.(*held).os.release() // what the kernel does when the process ends

	l := newLocker(b, Options{Hostname: "laptop"})
	l.holderState = func(store.Lock, identity) verdict { return holderElsewhere }
	lk, err := l.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire over a crashed holder: %v", err)
	}
	_ = lk.Release(ctx)
}

// Where no operating system lock can be taken, the identity rules apply as
// they did.
func TestNoOSLockFallsBackToIdentity(t *testing.T) {
	ctx := context.Background()
	a, _ := newStores(t)
	l := newLocker(a, Options{Hostname: "laptop"})
	l.takeOS = func(string) (*osLock, bool, error) { return nil, false, errors.New("no lock files here") }
	l.holderState = func(store.Lock, identity) verdict { return holderGone }
	insertLock(t, a, "web-07", "lock-dead", "laptop", 1, time.Now())
	lk, err := l.Acquire(ctx, "web-07", "discover")
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	if lk.Holder().ID == "lock-dead" {
		t.Error("the stale lock was not taken over")
	}
	if got, _ := a.LockHolder(ctx, "web-07"); got.OSLocked {
		t.Error("a lock without an operating system lock is marked as having one")
	}
}

// TestOSLockAcrossPIDNamespaces: the holder runs in a PID namespace of
// its own, where its process ID means nothing to this process; its lock is
// still told alive while it runs and taken over when it is killed.
func TestOSLockAcrossPIDNamespaces(t *testing.T) {
	probe := []string{"unshare", "--user", "--map-root-user", "--pid", "--fork", "--kill-child"}
	if err := exec.Command(probe[0], append(probe[1:], "true")...).Run(); err != nil { //nolint:gosec // G204: fixed arguments
		t.Skipf("cannot start a process in a new PID namespace here: %v", err)
	}
	ctx := context.Background()
	keyPath := filepath.Join(t.TempDir(), "key")
	if err := crypto.GenerateKeyFile(ctx, keyPath); err != nil {
		t.Fatal(err)
	}
	keys := store.Keys{Provider: crypto.KeyFileProvider{Path: keyPath}}
	s, err := store.Create(ctx, filepath.Join(t.TempDir(), "lemano", "lemano.db"), keys)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })

	h := startHolder(t, []string{helperStore + "=" + s.Path(), helperKey + "=" + keyPath}, probe...)
	l := New(s, Options{})
	if _, err := l.Acquire(ctx, "web-07", "discover"); !errors.Is(err, ErrHeld) {
		t.Fatalf("Acquire while the holder lives in another namespace: err = %v, want ErrHeld", err)
	}
	h.kill()
	// The namespace's init dies with unshare, and its processes with it,
	// a moment later.
	deadline := time.Now().Add(10 * time.Second)
	for {
		lk, err := l.Acquire(ctx, "web-07", "discover")
		if err == nil {
			_ = lk.Release(ctx)
			return
		}
		if !errors.Is(err, ErrHeld) || time.Now().After(deadline) {
			t.Fatalf("Acquire after the holder was killed: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

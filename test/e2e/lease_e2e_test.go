// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// Host leases decide which tests may run at the same time. Every test is
// parallel and takes a lease on each lab host it uses, before it touches
// the host:
//
//   - a shared lease (lease) is for a test that only reads the host: it
//     runs passes, read steps and commands that change nothing. Several
//     tests may share a host (see maxSharing);
//   - an exclusive lease (leaseExclusive) is for a test that changes the
//     host, or that needs to see it unchanged for a while: it runs alone
//     on that host, after the tests that share it have ended, and no test
//     starts on the host until it has put the host back.
//
// Tests that use different hosts overlap. A lease is released when the
// test ends, after the cleanup that puts the host back has run: leases are
// taken first, so their release is the last cleanup to run.
//
// A test takes every lease in a single call. The call never waits for a
// host while it holds another (see lockAll), so two tests that want the
// same hosts cannot wait for each other, and a test that queues for a host
// does not keep the others off the hosts it would use. A test with
// parallel subtests takes no lease itself: each subtest takes its own,
// because a parent that holds a host while its subtests wait for a free
// slot could keep the tests that wait for that host from finishing.
// Subtests that run in turn inside a test that holds a lease share it.
//
// The helpers that reach a host check that the test holds a lease on it
// (see needLease), so a test that forgets one fails instead of running
// beside a test that changes the host.

// Lab hosts that no target file in the state folder lists.
const (
	// hostPwOne is the host that logs in and runs sudo with passwords. A
	// pass under a sudo password ends with "sudo -K", which removes the
	// timestamps of every session of the account: two passes at once, from
	// two tests, break each other, so tests take it exclusively.
	hostPwOne = "debian-12-password" //nolint:gosec // a host name
	// hostPwTwo is the second one, so that two tests that use a
	// password host can run at the same time.
	hostPwTwo = "debian-12-password-2" //nolint:gosec // a host name
)

// revert hosts are named as lab/up.sh names them.
const (
	hostRevertDebian   = "revert-debian"
	hostRevertRocky    = "revert-rocky"
	hostRevertRocky2   = "revert-rocky-2"
	hostRevertUbuntu   = "revert-ubuntu-26-04"
	hostRevertInner    = "revert-inner"
	hostRevertPassword = "revert-password"
	hostRevertLockout  = "revert-lockout"
	hostRevertFresh    = "revert-fresh"
	hostRevertAt       = "revert-at"
	hostRevertImage    = "revert-image"
	hostExportSource   = "revert-export-source"
	hostExportFresh    = "revert-export-fresh"
)

// maxSharing is the number of tests that may share one host. Each of them
// opens SSH connections to it, and sshd refuses new connections at random
// when more than 10 are still unauthenticated (its MaxStartups default,
// which the lab keeps as a real server has it): this few tests on a host
// stay below that even when they all connect at the same moment. A pass
// that reads a host also takes seconds of the host's time, and the package
// manager's check on the Rocky host stops after 45 seconds, which many
// passes at once would run into.
const maxSharing = 8

var (
	hostLocksMu sync.Mutex
	hostLocks   = map[string]*hostLease{}

	// held records, by test name, the hosts a test holds and whether
	// exclusively.
	heldMu sync.Mutex
	held   = map[string]map[string]bool{}
)

// hostLease is the lease of one host: a lock that the tests that change
// the host take alone, and the tests that read it share, and the places
// that bound the sharing.
type hostLease struct {
	mu     sync.RWMutex
	shared chan struct{}
}

func leaseOf(name string) *hostLease {
	hostLocksMu.Lock()
	defer hostLocksMu.Unlock()
	l, ok := hostLocks[name]
	if !ok {
		l = &hostLease{shared: make(chan struct{}, maxSharing)}
		hostLocks[name] = l
	}
	return l
}

// lease takes a shared lease on hosts. The test has called t.Parallel
// before: a serial test that waits for a host holds up every other test.
func lease(t *testing.T, hosts ...string) {
	t.Helper()
	acquire(t, hosts, nil)
}

// leaseExclusive takes an exclusive lease on hosts.
func leaseExclusive(t *testing.T, hosts ...string) {
	t.Helper()
	acquire(t, nil, hosts)
}

// leases takes a shared lease on the hosts in shared and an exclusive one
// on those in exclusive, in one step.
func leases(t *testing.T, shared, exclusive []string) {
	t.Helper()
	acquire(t, shared, exclusive)
}

func acquire(t *testing.T, shared, exclusive []string) {
	t.Helper()
	mode := map[string]bool{}
	for _, h := range shared {
		mode[h] = mode[h] || false
	}
	for _, h := range exclusive {
		mode[h] = true
	}
	names := make([]string, 0, len(mode))
	for h := range mode {
		names = append(names, h)
	}
	slices.Sort(names)

	// Hosts the test or a test above it holds already are not locked again.
	var todo []string
	for _, h := range names {
		excl, ok := heldBy(t, h)
		switch {
		case ok && (excl || !mode[h]):
		case ok:
			t.Fatalf("lease: %s is held shared and asked for exclusively: take the exclusive lease first", h)
		default:
			todo = append(todo, h)
		}
	}
	if len(todo) == 0 {
		return
	}
	if holdsAny(t) {
		t.Fatalf("lease: %v asked for while other hosts are held: take every lease in one call", todo)
	}

	start := time.Now()
	lockAll(todo, mode)
	if waited := time.Since(start); waited > 5*time.Second {
		t.Logf("lease: waited %s for %v", waited.Round(time.Second), todo)
	}
	mine := map[string]bool{}
	for _, h := range todo {
		mine[h] = mode[h]
	}
	heldMu.Lock()
	held[t.Name()] = mine
	heldMu.Unlock()
	t.Cleanup(func() {
		heldMu.Lock()
		delete(held, t.Name())
		heldMu.Unlock()
		for _, h := range slices.Backward(todo) {
			unlockHost(h, mine[h])
		}
	})
}

// lockAll takes the leases of hosts, exclusive where mode says so. It never
// waits for a host while it holds another one: a test queued for a host it
// cannot have yet would otherwise keep every other test off the hosts it
// already holds, for as long as it queues. It waits for one host, and when
// the others are not free at once as well, lets all of them go and waits
// for the one that was not free.
func lockAll(hosts []string, mode map[string]bool) {
	var wait string
	for {
		var got []string
		if wait != "" {
			lockHost(wait, mode[wait])
			got = append(got, wait)
		}
		blocked := ""
		for _, h := range hosts {
			if h == wait {
				continue
			}
			if !tryLockHost(h, mode[h]) {
				blocked = h
				break
			}
			got = append(got, h)
		}
		if blocked == "" {
			return
		}
		for _, h := range got {
			unlockHost(h, mode[h])
		}
		wait = blocked
	}
}

func lockHost(h string, exclusive bool) {
	l := leaseOf(h)
	if exclusive {
		l.mu.Lock()
		return
	}
	l.mu.RLock()
	// The tests that share the host leave without waiting for anything
	// else, so waiting for a place to share does not hold anyone up for
	// long.
	l.shared <- struct{}{}
}

func tryLockHost(h string, exclusive bool) bool {
	l := leaseOf(h)
	if exclusive {
		return l.mu.TryLock()
	}
	if !l.mu.TryRLock() {
		return false
	}
	select {
	case l.shared <- struct{}{}:
		return true
	default:
		l.mu.RUnlock()
		return false
	}
}

func unlockHost(h string, exclusive bool) {
	l := leaseOf(h)
	if exclusive {
		l.mu.Unlock()
		return
	}
	<-l.shared
	l.mu.RUnlock()
}

// heldBy reports whether the test, or a test above it, holds a lease on
// host, and whether it is exclusive.
func heldBy(t *testing.T, host string) (exclusive, ok bool) {
	heldMu.Lock()
	defer heldMu.Unlock()
	name := t.Name()
	for {
		if m, found := held[name]; found {
			if excl, has := m[host]; has {
				return excl, true
			}
		}
		i := strings.LastIndex(name, "/")
		if i < 0 {
			return false, false
		}
		name = name[:i]
	}
}

// holdsAny reports whether the test, or a test above it, holds a lease.
func holdsAny(t *testing.T) bool {
	heldMu.Lock()
	defer heldMu.Unlock()
	name := t.Name()
	for {
		if len(held[name]) > 0 {
			return true
		}
		i := strings.LastIndex(name, "/")
		if i < 0 {
			return false
		}
		name = name[:i]
	}
}

// needLease fails the test unless it holds a lease on host, an exclusive
// one when exclusive is set. The helpers that reach a host call it.
func needLease(t *testing.T, host string, exclusive bool) {
	t.Helper()
	excl, ok := heldBy(t, host)
	switch {
	case !ok:
		t.Fatalf("%s: the test uses the host without a lease (see lease_e2e_test.go)", host)
	case exclusive && !excl:
		t.Fatalf("%s: the test changes the host with a shared lease (see lease_e2e_test.go)", host)
	}
}

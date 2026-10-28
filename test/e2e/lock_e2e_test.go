// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

// holdTarget starts a "lemano discover" for a target whose connection hangs
// in a tarpit, and returns once that process holds the target's lock: a pass
// takes the lock first and then connects, so a client in the tarpit means
// the lock is held. The connect timeout is long enough that the process is
// still there when the test is done with it. The target file lives in the
// test's targets folder under name.
func holdTarget(t *testing.T, e *env, name string) *proc {
	t.Helper()
	tp := newTarpit(t)
	e.writeTarget(targetSpec{name: name, host: tp.host, port: tp.port, credential: throwawayKey(t), connect: "5m"})
	holder := e.start("discover", name, "-f", e.targetsDir)
	tp.waitConn(t, 30*time.Second)
	if !holder.running() {
		t.Fatalf("the process holding the lock ended early (exit %d):\n%s", holder.code, holder.stderr.String())
	}
	return holder
}

// TestSecondWriterRefused is acceptance item 18: while one lemano process
// holds a target's lock, a second one for the same target fails at once with
// exit code 5, names the holder and says how to release the lock.
func TestSecondWriterRefused(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.initStore()
	holder := holdTarget(t, e, "busy")

	start := time.Now()
	res := e.discover(5, "busy")
	if elapsed := time.Since(start); elapsed > 15*time.Second {
		t.Errorf("the second process took %s to give up; it must not wait for the lock", elapsed)
	}
	if res.Error == nil || res.Error.Reason != "LockHeld" || res.Error.Holder == nil {
		t.Fatalf("error = %+v, want reason LockHeld with the holder", res.Error)
	}
	if res.Error.Holder.PID != holder.pid() || res.Error.Holder.Command != "discover" {
		t.Errorf("holder = %+v, want pid %d running discover", res.Error.Holder, holder.pid())
	}
	if res.Result != "" || res.PassID != "" {
		t.Errorf("a refused process still ran a pass: result = %q, pass = %q", res.Result, res.PassID)
	}

	human := e.expect(5, "discover", "busy", "-f", e.targetsDir)
	for _, want := range []string{"busy", "pid " + itoa(holder.pid()), "lemano unlock busy --force"} {
		if !strings.Contains(human.Stderr, want) {
			t.Errorf("stderr should contain %q:\n%s", want, human.Stderr)
		}
	}
	if !holder.running() {
		t.Errorf("the process that holds the lock ended while the second one was refused")
	}
}

// TestOtherTargetNotHeldUp is the second half of acceptance item 18: a lock
// is per target, so a pass on another target runs while one is held.
func TestOtherTargetNotHeldUp(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-12")
	lease(t, h.name)
	e := newEnv(t)
	e.initStore()
	holder := holdTarget(t, e, "busy")

	e.addHost(h)
	other := e.discover(0, h.name, "--accept-new-host-key")
	if other.Result != "changed" {
		t.Errorf("a pass on %s while busy is locked: result = %q, want changed", h.name, other.Result)
	}
	if !holder.running() {
		t.Errorf("the process that holds the lock ended")
	}
}

// TestStaleLockTakenOver is acceptance item 19: a lemano process killed with
// SIGKILL while it holds a lock leaves the lock behind, and the next pass
// takes it over, and logs it, because the process that held it is gone. The
// pass after that finds the lock released the normal way.
func TestStaleLockTakenOver(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.initStore()
	holder := holdTarget(t, e, "stale")
	pid := holder.pid()
	holder.kill()
	if holder.code != -1 {
		t.Fatalf("exit code of the killed process = %d, want -1 (ended by a signal)", holder.code)
	}

	// The target now points at an address where nothing listens, so the
	// pass fails to connect. That is not the point: the point is that the
	// pass got the lock, which it logs, instead of failing with exit code 5.
	host, port := closedPort(t)
	e.writeTarget(targetSpec{name: "stale", host: host, port: port, credential: throwawayKey(t)})
	r := e.expect(3, "discover", "stale", "-f", e.targetsDir, "-o", "json")
	res := decode[discoverOutput](t, r).Results[0]
	if res.Result != "unreachable" || res.Error == nil || res.Error.Reason != "Unreachable" {
		t.Errorf("pass after the kill: result = %q, error = %+v; want an unreachable pass, not a lock error", res.Result, res.Error)
	}
	if !strings.Contains(r.Stderr, "took over a stale lock") || !strings.Contains(r.Stderr, "previous_pid="+itoa(pid)) {
		t.Errorf("stderr should log the takeover of the lock of pid %d:\n%s", pid, r.Stderr)
	}

	again := e.expect(3, "discover", "stale", "-f", e.targetsDir)
	if strings.Contains(again.Stderr, "stale lock") {
		t.Errorf("a lock released normally was taken over again:\n%s", again.Stderr)
	}
}

// TestUnlockForce checks the other way out: unlock --force releases a lock
// whose holder is still there, says who held it, and a pass can then take
// the lock. Without --force it refuses.
func TestUnlockForce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.initStore()
	holder := holdTarget(t, e, "busy")

	e.expect(2, "unlock", "busy")
	if held := e.expect(5, "discover", "busy", "-f", e.targetsDir); !strings.Contains(held.Stderr, "locked") {
		t.Errorf("the lock should still be held after a refused unlock:\n%s", held.Stderr)
	}

	r := e.expect(0, "unlock", "busy", "--force")
	if !strings.Contains(r.Stdout, "pid "+itoa(holder.pid())) {
		t.Errorf("unlock should name the holder, pid %d:\n%s", holder.pid(), r.Stdout)
	}
	e.expect(1, "unlock", "busy", "--force") // nothing left to release

	host, port := closedPort(t)
	e.writeTarget(targetSpec{name: "busy", host: host, port: port, credential: throwawayKey(t)})
	res := e.discover(3, "busy")
	if res.Result != "unreachable" {
		t.Errorf("pass after the unlock: result = %q, want a pass that ran and found the host unreachable", res.Result)
	}
}

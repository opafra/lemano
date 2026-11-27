// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// rebootEnv turns the reboot test on. Only a host with a kernel of its
	// own can reboot: the containers of the lab share the lab host's boot ID,
	// so for them a restart is not a reboot.
	rebootEnv = "LEMANO_E2E_REBOOT"
	// rebootWait is how long the virtual machine has to come back.
	rebootWait = 5 * time.Minute
	// settleWait is how long a rebooted host has to finish starting.
	settleWait = 2 * time.Minute
)

// TestReboot checks that after the host reboots, the next
// pass says so and writes no generation, because the boot ID
// and the uptime are recorded on the pass and never count as a
// change. It reboots the host it runs on, so it only runs when
// LEMANO_E2E_REBOOT=1, against the virtual machine of the lab's
// second tier (LEMANO_LAB_STATE=lab/.state/vm).
func TestReboot(t *testing.T) {
	if os.Getenv(rebootEnv) != "1" {
		t.Skipf("set %s=1 to reboot the lab host: only a virtual machine can reboot", rebootEnv)
	}
	t.Parallel()
	h := pickHost(t, true)
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	passFirstBoot(t, r)
	bootBefore := r.read(t, "/proc/sys/kernel/random/boot_id")

	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	first := e.discover(0, h.name, "--accept-new-host-key")
	if first.Rebooted {
		t.Errorf("the first pass of a target says it rebooted")
	}
	if again := e.discover(0, h.name); again.Rebooted || again.Result != "unchanged" {
		t.Errorf("second pass without a reboot: rebooted = %v, result = %q; want false, unchanged", again.Rebooted, again.Result)
	}

	// Ask the host to reboot. The command may or may not come back before
	// the connection drops, so its outcome means nothing: what counts is a
	// boot ID that differs from the one before.
	_, _ = r.run(t.Context(), "systemctl reboot", true)
	waitForNewBoot(t, r, bootBefore)

	res := e.discover(0, h.name)
	if !res.Rebooted || res.Result != "unchanged" || res.Generation != nil {
		t.Errorf("pass after the reboot: rebooted = %v, result = %q, generation = %v; want rebooted, unchanged, no generation",
			res.Rebooted, res.Result, res.Generation)
	}
	hist := e.history(h.name, true)
	if len(hist.Generations) != 1 {
		t.Errorf("history: %d generations, want 1: a reboot is not a change", len(hist.Generations))
	}
	if n := len(hist.Passes); n != 3 || !hist.Passes[n-1].Rebooted || hist.Passes[0].Rebooted || hist.Passes[1].Rebooted {
		t.Errorf("history --passes: passes = %+v, want three, only the last marked rebooted", hist.Passes)
	}
	if hist.Passes[len(hist.Passes)-1].Result != "unchanged" {
		t.Errorf("the pass after the reboot was %q, want unchanged", hist.Passes[len(hist.Passes)-1].Result)
	}
	e.expect(0, "verify", h.name)
}

// waitForNewBoot polls the host over SSH until it answers with a boot ID
// other than old, which means it has been through a reboot, or fails the
// test when it does not within rebootWait. Polling for the new boot ID needs
// no guess about how long the shutdown takes, and cannot mistake the old
// system, still up in the first seconds after the command, for the new one.
// It then waits for the host to settle and drops the host's baseline, which
// was read before the boot.
func waitForNewBoot(t *testing.T, r remote, old string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), rebootWait)
	defer cancel()
	var last error
	for {
		out, err := r.run(ctx, "cat /proc/sys/kernel/random/boot_id", false)
		switch {
		case err != nil:
			last = err
		case strings.TrimSpace(out) != old:
			waitSettled(t, r)
			forgetBaseline(r.host.name)
			rebootedMu.Lock()
			rebooted[r.host.name] = true
			rebootedMu.Unlock()
			return
		default:
			last = nil
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s did not come back with a new boot ID within %s (last error: %v)", r.host.name, rebootWait, last)
		case <-time.After(2 * time.Second):
		}
	}
}

var (
	rebootedMu sync.Mutex
	// rebooted holds the hosts that have been through a reboot in this run.
	rebooted = map[string]bool{}
)

// passFirstBoot reboots a host that has not been rebooted in this run. The
// first boot of a cloud image does work no other boot does (the machine
// ID is committed, for one), which a comparison of the first boot with the
// next would show as changes; the test that follows then compares two
// ordinary boots. The test holds the host exclusively.
func passFirstBoot(t *testing.T, r remote) {
	t.Helper()
	rebootedMu.Lock()
	done := rebooted[r.host.name]
	rebootedMu.Unlock()
	if done {
		return
	}
	before := r.read(t, "/proc/sys/kernel/random/boot_id")
	_, _ = r.run(t.Context(), "systemctl reboot", true)
	waitForNewBoot(t, r, before)
}

// settledScript prints "settled" once systemd has finished starting the
// system and the fsck daemon, which starts with the boot and leaves when it
// has been idle for a while, is gone.
const settledScript = `state=$(systemctl is-system-running 2>/dev/null) || true
case $state in
running | degraded) ;;
*) echo "still starting: $state"; exit 0 ;;
esac
if systemctl is-active --quiet systemd-fsckd.service; then
	echo "systemd-fsckd is still running"
	exit 0
fi
echo settled
`

// waitSettled waits until a rebooted host has finished starting, so that a
// read of it now finds what a read a minute later finds: units that run at
// the boot and stop by themselves would otherwise show as changes between
// two passes. A host that does not settle in settleWait is left as it is,
// and what the test then reads says why.
func waitSettled(t *testing.T, r remote) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), settleWait)
	defer cancel()
	for {
		out, err := r.run(ctx, settledScript, false)
		if err == nil && strings.TrimSpace(out) == "settled" {
			return
		}
		select {
		case <-ctx.Done():
			t.Logf("%s had not settled after %s: %s (%v)", r.host.name, settleWait, strings.TrimSpace(out), err)
			return
		case <-time.After(2 * time.Second):
		}
	}
}

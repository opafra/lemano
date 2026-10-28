// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"context"
	"os"
	"strings"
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
)

// TestReboot is acceptance item 15b: after the host reboots, the next pass
// says so and writes no generation, because the boot ID and the uptime are
// recorded on the pass and never count as a change. It reboots the host it
// runs on, so it only runs when LEMANO_E2E_REBOOT=1, against the virtual
// machine of the lab's second tier (LEMANO_LAB_STATE=lab/.state/vm).
func TestReboot(t *testing.T) {
	if os.Getenv(rebootEnv) != "1" {
		t.Skipf("set %s=1 to reboot the lab host: only a virtual machine can reboot", rebootEnv)
	}
	t.Parallel()
	h := pickHost(t, true)
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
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

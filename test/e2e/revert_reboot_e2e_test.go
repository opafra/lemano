// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestRevertTrialReboot reboots the virtual machine while a trial's
// window is open. The undo timer is a transient unit in /run and does not
// survive, but the trial's boot unit does: it puts the old files back
// before the SSH server starts, and removes itself and the trial's folder,
// so the machine never boots into an unconfirmed change. A container
// shares its host's boot and cannot show it.
//
// The case where the boot undo leaves the folder behind is run by
// TestRevertCLI's unfinished-trial scenario, against a folder made by
// hand.
func TestRevertTrialReboot(t *testing.T) {
	h := vmHost(t)
	t.Parallel()
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	root := func(script string) string {
		t.Helper()
		return r.must(t, script, true)
	}

	const file = "/etc/ssh/sshd_config.d/10-lemano-vm-trial.conf"
	const before, during = "LoginGraceTime 90\n", "LoginGraceTime 100\n"
	r.restore(t, "rm -f "+file+"\n"+
		"for u in $(systemctl list-units --all --plain --no-legend 'lemano-trial-*' | cut -d' ' -f1); do systemctl stop \"$u\" || true; done\n"+
		"rm -f /etc/systemd/system/lemano-trial-boot-* /etc/systemd/system/*.wants/lemano-trial-boot-*; systemctl daemon-reload\n"+
		"rm -rf /var/lib/lemano/trial/*; rmdir /var/lib/lemano/trial /var/lib/lemano 2>/dev/null || true")
	root(fmt.Sprintf("printf '%s' >%s && chmod 0644 %s && { ! command -v restorecon >/dev/null || restorecon %s; }", before, file, file, file))
	bootBefore := r.read(t, "/proc/sys/kernel/random/boot_id")

	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	e.discover(0, h.name, "--accept-new-host-key")
	n := e.latestGeneration(h.name)
	root(fmt.Sprintf("printf '%s' >%s", during, file))
	e.discover(0, h.name)

	// A long window, a person at a terminal who has answered yes and is
	// asked to keep the change: the files are written and the host's timer
	// is armed.
	run := e.startOnTerminal("revert", h.name, "--to", fmt.Sprint(n), "-f", e.targetsDir, file, "--trial=30m")
	run.waitQuestions(1)
	run.answer("yes")
	run.waitQuestions(2)
	if got := root("cat " + file); got != before {
		t.Fatalf("the file while the trial runs: %q, want the reverted content %q", got, before)
	}
	if units := r.trialUnits(t); units == "" {
		t.Fatalf("no trial unit while the window is open")
	}
	folders := r.trialFolders(t)
	if len(folders) != 1 {
		t.Fatalf("trial folders while the window is open: %v, want one", folders)
	}
	id := folders[0]

	// The person's terminal goes with the machine: nothing can answer.
	run.abandon()
	time.Sleep(3 * time.Second)
	if got := root("cat " + file); got != before {
		t.Fatalf("the file after the command was abandoned: %q: ending the command must not end the trial", got)
	}
	_, _ = r.run(t.Context(), "systemctl reboot", true)
	waitForNewBoot(t, r, bootBefore)

	// After the boot: the unit ran before sshd started, which accepted the
	// login that waitForNewBoot made. The old files are back and nothing
	// of the trial is left.
	if got := root("cat " + file); got != during {
		t.Errorf("the file after the reboot: %q, want the content it had before the revert %q", got, during)
	}
	if units := r.trialUnitsLeft(t); units != "" {
		t.Errorf("trial units after the reboot:\n%s", units)
	}
	if after := r.trialFolders(t); len(after) != 0 {
		t.Errorf("trial folders after the reboot: %v, want none (the trial was %s)", after, id)
	}
	if got := strings.TrimSpace(root("sshd -t && echo valid")); got != "valid" {
		t.Errorf("sshd's configuration after the reboot: %q", got)
	}
	t.Logf("the boot unit in the journal:\n%s", root("journalctl -b -o cat -u lemano-trial-boot-"+id+".service | cat"))
	e.discover(0, h.name)
	if obj := e.expect(0, "target", "show", h.name, "-o", "json").Stdout; strings.Contains(obj, "UnfinishedTrial") {
		t.Errorf("an unfinished trial is reported after the boot undo:\n%s", obj)
	}
}

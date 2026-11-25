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
// window is open. The undo timer is a transient unit in /run, so it does
// not survive: the new files stay, the next pass says an unfinished trial
// is on the host, and lemano target end-trial puts the old files back.
// That is the behaviour the security page states; a container shares its
// host's boot and cannot show it.
//
// Only --undo is run here. --keep removes the same folder and leaves the
// files, and TestRevertCLI's unfinished-trial scenario runs it against a
// folder made by hand; a second reboot would add minutes for no other
// path.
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

	// After the boot: the files of the trial are in place, nothing is
	// left to undo them, and the trial's folder is.
	if got := root("cat " + file); got != before {
		t.Errorf("the file after the reboot: %q, want the trial's content %q", got, before)
	}
	if units := r.trialUnits(t); units != "" {
		t.Errorf("a trial unit survived the reboot:\n%s", units)
	}
	if after := r.trialFolders(t); len(after) != 1 || after[0] != id {
		t.Errorf("trial folders after the reboot: %v, want only %s", after, id)
	}
	e.discover(0, h.name)
	obj := e.expect(0, "target", "show", h.name, "-o", "json").Stdout
	if !strings.Contains(obj, `"type": "UnfinishedTrial"`) ||
		!strings.Contains(obj, "an unfinished trial was found on the host ("+id) ||
		!strings.Contains(obj, "lemano target end-trial "+h.name+" --undo") {
		t.Errorf("no UnfinishedTrial condition for %s after the reboot:\n%s", id, obj)
	}

	end := e.expect(0, "target", "end-trial", h.name, "--undo", "-f", e.targetsDir)
	if !strings.Contains(end.Stdout, id) {
		t.Errorf("end-trial does not name the trial %s:\n%s", id, end.Stdout)
	}
	if got := root("cat " + file); got != during {
		t.Errorf("the file after end-trial --undo: %q, want the content before the revert %q", got, during)
	}
	if left := r.trialFolders(t); len(left) != 0 {
		t.Errorf("end-trial --undo left folders: %v", left)
	}
	if obj := e.expect(0, "target", "show", h.name, "-o", "json").Stdout; strings.Contains(obj, "UnfinishedTrial") {
		t.Errorf("the condition stays after end-trial:\n%s", obj)
	}
}

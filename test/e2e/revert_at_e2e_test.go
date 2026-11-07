// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/writestep"
)

// atHostPrepare makes the host take the at path of the write step: it has
// at and atd (the image installs them), and systemd-run is moved out of
// the way, put back when the test ends along with any job and trial
// folder the test left.
func atHostPrepare(t *testing.T, h *revertHost) {
	t.Helper()
	if out := strings.TrimSpace(h.root("command -v at && command -v atrm && (systemctl is-active atd || true)")); !strings.Contains(out, "active") {
		t.Fatalf("the host has no running atd: %q", out)
	}
	const away = "/usr/local/lib/lemano-e2e-systemd-run"
	h.cleanup("if [ -e " + away + " ]; then mv " + away + " \"$(cat " + away + ".path)\" && rm -f " + away + ".path; fi\n" +
		"for j in $(atq | cut -f1); do atrm \"$j\"; done\n" +
		"rm -rf /var/lib/lemano/trial/* && rmdir /var/lib/lemano/trial /var/lib/lemano 2>/dev/null || true")
	h.root("p=$(command -v systemd-run) && printf '%s\\n' \"$p\" >" + away + ".path && mv \"$p\" " + away)
	if out := strings.TrimSpace(h.root("command -v systemd-run || echo gone")); out != "gone" {
		t.Fatalf("systemd-run is still found: %q", out)
	}
}

// atLatest finds the time the revert printed for the host's own undo.
var atLatest = regexp.MustCompile(`by the host at (\S+) at the latest`)

// TestRevertCLITrialAt runs a trial on a host without systemd-run, where
// the write step schedules the undo with at. A person who answers after
// the window has run out is told so; the host undid the change by itself
// through the at job, and the trial is recorded as undone. The other
// part: a trial that nothing finished is ended with end-trial --keep,
// which removes the at job.
func TestRevertCLITrialAt(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertAt)
	r := newRevertCLI(t, hostRevertAt, "", nil)
	h := r.h.with(t)
	atHostPrepare(t, h)

	const dir = "/etc/lemano-revert-at"
	const file = dir + "/app.conf"
	h.cleanup("rm -rf " + dir)
	n := r.drift("mkdir -p "+dir+" && printf 'one\\n' >"+file, "printf 'two\\n' >"+file)

	var scheduled, how string
	var undoSeen time.Time
	start := time.Now()
	hold := func(answer int) {
		if answer != 1 {
			return
		}
		// The second question, to keep the trial, is on the screen: the
		// change is written and the host's timer is armed.
		if got := h.content(file); got != "one\n" {
			t.Errorf("the file while the trial runs: %q, want the reverted content", got)
		}
		scheduled = strings.TrimSpace(h.root("atq"))
		how = strings.TrimSpace(h.root("cat /var/lib/lemano/trial/*/how"))
		// The person does not answer: the window runs out and the host
		// puts the file back.
		deadline := time.Now().Add(4 * time.Minute)
		for h.content(file) != "two\n" {
			if time.Now().After(deadline) {
				t.Errorf("the at job did not undo the trial within 4 minutes; the file is %q", h.content(file))
				return
			}
			time.Sleep(2 * time.Second)
		}
		undoSeen = time.Now()
		t.Logf("the at job undid the trial %s after the start", time.Since(start).Round(time.Second))
	}
	out := r.e.terminalHold(hold, []string{"yes", "yes"}, "revert", r.name, "--to", fmt.Sprint(n), "-f", r.e.targetsDir, file, "--trial=1m")
	t.Logf("the revert, answered after the window:\n%s", out.Stdout)
	if out.Code != 1 || !strings.Contains(out.Stdout, "it was undone by the timer") {
		t.Errorf("the late answer: exit %d, want 1 and a line saying the timer undid the trial", out.Code)
	}
	// The time the revert printed as the latest the host undoes is the time
	// the at job really ran, not the end of the window: the undo is seen
	// at that time or just after, and never before the window.
	if m := atLatest.FindStringSubmatch(out.Stdout); m == nil {
		t.Errorf("the revert printed no time for the host's undo:\n%s", out.Stdout)
	} else if printed, err := time.Parse(time.RFC3339, m[1]); err != nil {
		t.Errorf("the printed time %q: %v", m[1], err)
	} else {
		if undoSeen.After(printed.Add(6 * time.Second)) {
			t.Errorf("the undo was seen at %s, after the %s the revert printed as the latest", undoSeen.UTC().Format(time.RFC3339), m[1])
		}
		if printed.Before(start.Add(time.Minute)) {
			t.Errorf("the printed time %s is before the end of the 1m window", m[1])
		}
	}
	if how != "at" {
		t.Errorf("the trial was armed with %q, want at", how)
	}
	if scheduled == "" {
		t.Errorf("atq shows no job while the trial runs: %q", scheduled)
	}
	if got := h.content(file); got != "two\n" {
		t.Errorf("the file after the trial: %q, want the content before the revert", got)
	}
	if left := strings.TrimSpace(h.root("atq")); left != "" {
		t.Errorf("an at job is left: %q", left)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("the trial left: %q", left)
	}
	// A pass reads what the host did only a minute after the window, in
	// case its clock is a little late: the first pass after that records
	// how the trial ended.
	var outcome string
	for deadline := time.Now().Add(3 * time.Minute); outcome != "reverted" && time.Now().Before(deadline); {
		r.discover()
		for _, g := range r.history().Generations {
			if g.Trigger == "trial" && g.Trial != nil {
				outcome = g.Trial.Outcome
			}
		}
		if outcome == "pending" {
			time.Sleep(5 * time.Second)
		}
	}
	if outcome != "reverted" {
		t.Errorf("the trial's outcome is %q, want reverted (the host undid it)", outcome)
	}

	// A trial answered in time: confirming removes the at job and the
	// trial folder, and the host keeps the change.
	h.root("printf 'two\\n' >" + file)
	r.discover()
	kept := r.revert(0, n, file, "--trial=2m", "--auto-approve", "--auto-confirm")
	if !strings.Contains(kept.Stdout, "Trial confirmed (--auto-confirm): the host keeps the changes.") {
		t.Errorf("revert output:\n%s", kept.Stdout)
	}
	if got := h.content(file); got != "one\n" {
		t.Errorf("the file after a confirmed trial: %q", got)
	}
	if left := strings.TrimSpace(h.root("atq")); left != "" {
		t.Errorf("confirming left an at job: %q", left)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("a confirmed trial left: %q", left)
	}

	// A trial whose job is gone (the queue was emptied, as after a reboot
	// that lost it) is ended with end-trial; while the job is queued the
	// trial is running and end-trial refuses it.
	id, err := writestep.NewTrialID()
	if err != nil {
		t.Fatal(err)
	}
	res := h.apply(writestep.Request{
		Trial: &writestep.Trial{ID: id, Window: 8 * time.Second},
		Changes: []writestep.Change{
			writestep.Write{Path: file, Content: []byte("three\n"), Mode: "0644", Owner: "root", Group: "root", Expect: h.sha(file)},
		},
	})
	expectAnswer(t, res, 0, writestep.Applied, "")
	if got := strings.TrimSpace(h.root("atq")); got == "" {
		t.Fatalf("atq is empty after a trial was armed")
	}
	r.discover()
	r.e.expect(2, "target", "end-trial", r.name, "--keep", "-f", r.e.targetsDir)
	h.root("for j in $(atq | cut -f1); do atrm \"$j\"; done")
	r.discover()
	end := r.e.expect(0, "target", "end-trial", r.name, "--keep", "-f", r.e.targetsDir)
	if !strings.Contains(end.Stdout, "keep applied") {
		t.Errorf("end-trial output: %s", end.Stdout)
	}
	if left := strings.TrimSpace(h.root("atq")); left != "" {
		t.Errorf("end-trial --keep left an at job: %q", left)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("end-trial --keep left: %q", left)
	}
	if got := h.content(file); got != "three\n" {
		t.Errorf("the file after keeping: %q, want the trial's change", got)
	}
}

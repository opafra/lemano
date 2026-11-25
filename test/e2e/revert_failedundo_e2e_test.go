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

// A trial whose undo began and did not finish (here an entry of its
// folder cannot be read, so the timer's undo fails) is not lost: the next
// pass reports the trial as unfinished, saying the undo did not finish, a
// revert is refused while it is on the host, and end-trial --undo takes
// the undo up again and finishes it.
func TestRevertFailedUndo(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertDebian)
	r := newRevertCLI(t, hostRevertDebian, "", nil)
	h := r.h.with(t)

	const dir = "/etc/lemano-revert-failed"
	const file = dir + "/app.conf"
	const clean = "rm -rf " + dir + "; rm -rf /var/lib/lemano/trial/*; rmdir /var/lib/lemano/trial /var/lib/lemano 2>/dev/null || true\n" +
		"for u in $(systemctl list-units --all --plain --no-legend 'lemano-trial-*' | cut -d' ' -f1); do systemctl stop \"$u\" || true; done\n" +
		"rm -f /etc/systemd/system/lemano-trial-boot-* /etc/systemd/system/*.wants/lemano-trial-boot-*; systemctl daemon-reload"
	h.cleanup(clean)
	h.root(clean)
	n := r.drift("mkdir -p "+dir+" && printf 'one\\n' >"+file, "printf 'two\\n' >"+file)

	var id string
	hold := func(answer int) {
		if answer != 1 {
			return
		}
		// The trial is armed: spoil its first entry, then wait for the
		// window to run out and the timer's undo to fail.
		id = strings.TrimSpace(h.root("ls /var/lib/lemano/trial | head -n 1"))
		if id == "" {
			t.Error("no trial folder while the trial runs")
			return
		}
		h.root("sed -i 's/^lemano_m_kind=file$/lemano_m_kind=weird/' /var/lib/lemano/trial/" + id + "/e*.meta")
		deadline := time.Now().Add(3 * time.Minute)
		for h.root("ls /var/lib/lemano/trial/"+id+" | grep -x failed || true") == "" {
			if time.Now().After(deadline) {
				t.Errorf("the undo did not fail within 3 minutes; the folder holds %q", h.root("ls /var/lib/lemano/trial/"+id))
				return
			}
			time.Sleep(2 * time.Second)
		}
	}
	r.e.terminalHold(hold, []string{"yes", "yes"}, "revert", r.name, "--to", fmt.Sprint(n), "-f", r.e.targetsDir, file, "--trial=1m")
	if id == "" || t.Failed() {
		return
	}

	r.discover()
	obj := r.e.expect(0, "target", "show", r.name, "-o", "json").Stdout
	if !strings.Contains(obj, `"type": "UnfinishedTrial"`) || !strings.Contains(obj, "the undo of a trial did not finish on the host ("+id) {
		t.Fatalf("no UnfinishedTrial condition for the failed undo:\n%s", obj)
	}
	// A new revert is refused, as a trial still to be finished.
	r.revert(2, n, file, "--no-trial", "--auto-approve")

	// Put the entry right, as a person who read the journal would, and
	// take the undo up again.
	h.root("sed -i 's/^lemano_m_kind=weird$/lemano_m_kind=file/' /var/lib/lemano/trial/" + id + "/e*.meta")
	res := r.e.expect(0, "target", "end-trial", r.name, "--undo", "-f", r.e.targetsDir)
	if !strings.Contains(res.Stdout, "Trial "+id+" of "+r.name+": undo applied") {
		t.Errorf("end-trial output: %s", res.Stdout)
	}
	if got := h.content(file); got != "two\n" {
		t.Errorf("the file after the undo was taken up again: %q, want the content before the revert", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("end-trial left: %q", left)
	}
	if obj := r.e.expect(0, "target", "show", r.name, "-o", "json").Stdout; strings.Contains(obj, "UnfinishedTrial") {
		t.Errorf("the condition stays:\n%s", obj)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// armedAsRunning arms a trial on a file and marks its undo as running.
func armedAsRunning(t *testing.T) (h *host, dir, conf string) {
	t.Helper()
	h = trialHost(t)
	owner, group := h.owner()
	conf = h.path("etc", "ssh", "sshd_config")
	confSum := h.write(conf, []byte("Port 22\n"), 0o644)
	h.apply("sh", h.trialRequest(time.Minute,
		Write{Path: conf, Content: []byte("Port 2\n"), Mode: "0644", Owner: owner, Group: group, Expect: confSum},
	))
	dir = filepath.Join(h.trialDir, testTrialID)
	if err := os.Rename(filepath.Join(dir, "pending"), filepath.Join(dir, "running")); err != nil {
		t.Fatal(err)
	}
	return h, dir, conf
}

// An undo that began a moment ago is still running: a second one is
// refused, so two never restore the same files.
func TestUndoRefusesRecentRunning(t *testing.T) {
	h, dir, conf := armedAsRunning(t)
	a := h.entry("sh", "lemano_w_undo", testTrialID)
	if a.Status != Skipped || !strings.Contains(a.Reason, "still running") {
		t.Fatalf("undo of a running undo: %+v", a)
	}
	if _, err := os.Stat(filepath.Join(dir, "running")); err != nil {
		t.Error("the running marker was taken over")
	}
	if h.read(conf) != "Port 2\n" {
		t.Error("the file was restored by the second undo")
	}
}

// A running marker older than five minutes is a lost undo (its host went
// down): it is taken up again.
func TestUndoTakesOverOldRunning(t *testing.T) {
	h, _, conf := armedAsRunning(t)
	h.fake("find", `case "$*" in *-cmin*) printf '%s\n' "$1" ;; *) exec /usr/bin/find "$@" ;; esac`)
	a := h.entry("sh", "lemano_w_undo", testTrialID)
	if a.Status != Applied || a.Op != OpUndo {
		t.Fatalf("undo of an old running undo: %+v", a)
	}
	if h.read(conf) != "Port 22\n" {
		t.Error("the file is not restored")
	}
}

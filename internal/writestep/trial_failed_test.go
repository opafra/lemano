// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An undo that does not finish leaves the folder marked failed, which
// confirming refuses to keep and a second undo takes up and finishes.
func TestFailedUndoIsMarkedAndTakenUpAgain(t *testing.T) {
	h := trialHost(t)
	owner, group := h.owner()
	conf := h.path("etc", "ssh", "sshd_config")
	confSum := h.write(conf, []byte("Port 22\n"), 0o644)
	h.apply("sh", h.trialRequest(time.Minute,
		Write{Path: conf, Content: []byte("Port 2\n"), Mode: "0644", Owner: owner, Group: group, Expect: confSum},
		Reload{Unit: "sshd.service"},
	))
	dir := filepath.Join(h.trialDir, testTrialID)
	cmd := exec.CommandContext(t.Context(), "sh", filepath.Join(dir, "undo.sh")) //nolint:gosec // the script under test
	cmd.Env = append(h.env, "SSHD_RC=255")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the undo succeeded although sshd -t fails:\n%s", out)
	}
	for marker, want := range map[string]bool{"failed": true, "running": false, "pending": false} {
		if _, err := os.Stat(filepath.Join(dir, marker)); (err == nil) != want {
			t.Errorf("marker %s present = %v, want %v", marker, err == nil, want)
		}
	}

	if a := h.entry("sh", "lemano_w_confirm", testTrialID); a.Status != Skipped || !strings.Contains(a.Reason, "did not finish") {
		t.Errorf("confirming a failed undo: %+v", a)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("the folder of a failed undo was removed by a confirmation")
	}

	// Run again, with sshd's check passing, it finishes and removes the folder.
	a := h.entry("sh", "lemano_w_undo", testTrialID)
	if a.Status != Applied || a.Op != OpUndo {
		t.Fatalf("undo again: %+v", a)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("the folder is still there after the undo finished")
	}
	if h.read(conf) != "Port 22\n" {
		t.Error("the file is not restored")
	}
}

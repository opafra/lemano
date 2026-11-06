// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The user who owns the folder swaps the file for a link to a root file
// while the trial copies it: the copy, read as that user, fails, and
// nothing is written.
func TestTrialCopyInAUserFolderNeverReadsARootFile(t *testing.T) {
	h := trialHost(t)
	dir := h.userFolder("home", "u", ".ssh")
	keys := filepath.Join(dir, "authorized_keys")
	old := h.write(keys, []byte("ssh-ed25519 OLD u\n"), 0o600)
	if err := os.Chown(keys, folderUser, folderUser); err != nil {
		t.Fatal(err)
	}
	victim := h.path("etc", "shadow")
	h.write(victim, []byte("root:$6$SECRET:0:0\n"), 0o600)
	h.fake("cat", `if [ "$2" = "$KEYS" ]; then mv "$2" "$2.real"; ln -s "$VICTIM" "$2"; "$REAL_CAT" "$@"; rc=$?; rm -f "$2"; mv "$2.real" "$2"; exit $rc; fi
exec "$REAL_CAT" "$@"`)
	h.env = append(h.env, "KEYS="+keys, "VICTIM="+victim, "REAL_CAT="+realTool(t, "cat"))
	u := strconv.Itoa(folderUser)
	res := h.apply("sh", h.trialRequest(10*time.Minute,
		Write{Path: keys, Content: []byte("ssh-ed25519 NEW u\n"), Mode: "0600", Owner: u, Group: u, Expect: old}))
	if a := res.Answers[0]; a.Op != OpTrial || a.Status != Failed {
		t.Fatalf("trial answer %+v, want failed", a)
	}
	if got := h.read(keys); got != "ssh-ed25519 OLD u\n" {
		t.Errorf("the user's file holds %q", got)
	}
	if _, err := os.Stat(filepath.Join(h.trialDir, testTrialID)); err == nil {
		t.Error("the trial folder is left, with whatever was copied")
	}
}

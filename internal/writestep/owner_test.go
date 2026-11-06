// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The account the folder tests hand folders to: nobody, which every
// Linux system has.
const folderUser = 65534

// userFolder makes the folders of PATH, below the test tree, belong to the
// ordinary user folderUser, with the test tree itself readable by anyone,
// as a home folder below a root-owned /home. It skips the test unless it
// runs as root with setpriv and getent.
func (h *host) userFolder(elem ...string) string {
	h.t.Helper()
	if !isRoot() {
		h.t.Skip("acting as another user needs root")
	}
	for _, tool := range []string{"setpriv", "getent", "readlink"} {
		if _, err := exec.LookPath(tool); err != nil {
			h.t.Skipf("%s is not installed", tool)
		}
	}
	if err := exec.CommandContext(h.t.Context(), "getent", "passwd", "65534").Run(); err != nil {
		h.t.Skip("no account for nobody")
	}
	for _, d := range []string{filepath.Dir(h.root), h.root} {
		if err := os.Chmod(d, 0o755); err != nil { //nolint:gosec // a test folder
			h.t.Fatal(err)
		}
	}
	dir := h.path(elem...)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.t.Fatal(err)
	}
	for d := dir; d != h.root; d = filepath.Dir(d) {
		if err := os.Chown(d, folderUser, folderUser); err != nil {
			h.t.Fatal(err)
		}
	}
	return dir
}

// ownerOf returns the owner and the mode of p, without following a link.
func ownerOf(t *testing.T, p string) (int, os.FileMode) {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return int(fi.Sys().(*syscall.Stat_t).Uid), fi.Mode().Perm()
}

// In a folder an ordinary user owns, the file is written as that user.
func TestWriteInAUserFolderActsAsItsOwner(t *testing.T) {
	h := newHost(t)
	dir := h.userFolder("home", "u", ".ssh")
	keys := filepath.Join(dir, "authorized_keys")
	old := h.write(keys, []byte("ssh-ed25519 OLD u\n"), 0o600)
	if err := os.Chown(keys, folderUser, folderUser); err != nil {
		t.Fatal(err)
	}
	u := strconv.Itoa(folderUser)
	res := h.apply("sh", h.request(Write{Path: keys, Content: []byte("ssh-ed25519 NEW u\n"), Mode: "0600", Owner: u, Group: u, Expect: old}))
	if a := res.Answers[0]; a.Status != Applied {
		t.Fatalf("answer %+v, want applied", a)
	}
	if got := h.read(keys); got != "ssh-ed25519 NEW u\n" {
		t.Errorf("content %q", got)
	}
	if uid, mode := ownerOf(t, keys); uid != folderUser || mode != 0o600 {
		t.Errorf("owner %d mode %o, want %d 600", uid, mode, folderUser)
	}
}

// The user who owns the folder swaps the temporary file for a link to a
// root file between its creation and its chown: the chown, run as that
// user, cannot reach the root file.
func TestSwappedTemporaryFileNeverReachesARootFile(t *testing.T) {
	h := newHost(t)
	dir := h.userFolder("home", "u", ".ssh")
	keys := filepath.Join(dir, "authorized_keys")
	old := h.write(keys, []byte("ssh-ed25519 OLD u\n"), 0o600)
	if err := os.Chown(keys, folderUser, folderUser); err != nil {
		t.Fatal(err)
	}
	victim := h.path("etc", "victim")
	h.write(victim, []byte("root:$6$secret:0:0\n"), 0o640)
	h.fake("chown", `for a; do t=$a; done
case $t in */.lemano-*) mv "$t" "$t.away"; ln -s "$VICTIM" "$t" ;; esac
exec "$REAL_CHOWN" "$@"`)
	h.env = append(h.env, "VICTIM="+victim, "REAL_CHOWN="+realTool(t, "chown"))
	u := strconv.Itoa(folderUser)
	res := h.apply("sh", h.request(Write{Path: keys, Content: []byte("ssh-ed25519 NEW u\n"), Mode: "0644", Owner: u, Group: u, Expect: old}))
	if a := res.Answers[0]; a.Status == Applied {
		t.Errorf("answer %+v, want the write refused", a)
	}
	if uid, mode := ownerOf(t, victim); uid != 0 || mode != 0o640 {
		t.Errorf("the root file is now owned by %d with mode %o", uid, mode)
	}
}

// Where root would have to act for another user, or where no single user
// owns the folders, the write and the removal are refused.
func TestWriteRefusedInAFolderAnotherUserCanChange(t *testing.T) {
	cases := []struct {
		name  string
		setup func(h *host) (path, expect, owner string)
		want  string
	}{
		{"a root file in a user folder", func(h *host) (string, string, string) {
			dir := h.userFolder("home", "u")
			p := filepath.Join(dir, "root.conf")
			return p, h.write(p, []byte("x\n"), 0o644), strconv.Itoa(folderUser)
		}, "belongs to someone else"},
		{"a new file given to root", func(h *host) (string, string, string) {
			dir := h.userFolder("home", "u")
			return filepath.Join(dir, "new.conf"), Absent, "0"
		}, "its owner would be someone else"},
		{"folders of different users", func(h *host) (string, string, string) {
			dir := h.userFolder("home", "u")
			sub := filepath.Join(dir, "shared")
			if err := os.Mkdir(sub, 0o755); err != nil { //nolint:gosec // a test folder
				h.t.Fatal(err)
			}
			if err := os.Chown(sub, 1, 1); err != nil {
				h.t.Fatal(err)
			}
			return filepath.Join(sub, "f.conf"), Absent, "1"
		}, "folders of different users"},
		{"a folder every user can change", func(h *host) (string, string, string) {
			dir := h.path("srv", "open")
			if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // a test folder
				h.t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o777); err != nil { //nolint:gosec // the case under test
				h.t.Fatal(err)
			}
			_ = h.userFolder()
			return filepath.Join(dir, "f.conf"), Absent, "0"
		}, "every user can change"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t)
			p, expect, owner := tc.setup(h)
			res := h.apply("sh", h.request(Write{Path: p, Content: []byte("new\n"), Mode: "0644", Owner: owner, Group: owner, Expect: expect}))
			a := res.Answers[0]
			if a.Status != Failed || !strings.Contains(a.Reason, "refused") || !strings.Contains(a.Reason, tc.want) {
				t.Errorf("answer %+v, want refused: %s", a, tc.want)
			}
			if expect == Absent {
				if _, err := os.Lstat(p); err == nil {
					t.Error("the file was created")
				}
			} else if h.read(p) != "x\n" {
				t.Error("the file was written")
			}
			if l := h.leftovers(); len(l) != 0 {
				t.Errorf("temporary files left: %v", l)
			}
		})
	}
}

// A file of root in a user's folder is never removed by root.
func TestDeleteRefusedForAnotherUsersFileInAUserFolder(t *testing.T) {
	h := newHost(t)
	dir := h.userFolder("home", "u")
	p := filepath.Join(dir, "root.conf")
	s := h.write(p, []byte("x\n"), 0o644)
	res := h.apply("sh", h.request(Delete{Path: p, Expect: s}))
	if a := res.Answers[0]; a.Status != Failed || !strings.Contains(a.Reason, "belongs to someone else") {
		t.Errorf("answer %+v, want refused", a)
	}
	if h.read(p) != "x\n" {
		t.Error("the file was removed")
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/opafra/lemano/internal/wire"
)

// A user who owns the folder of a file swaps it for a link to a root file
// between the content read's checks and its base64: the read, run as that
// user, cannot reach the root file. A file of that user is still read.
func TestContentInAUserFolderIsReadAsItsOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("acting as another user needs root")
	}
	for _, tool := range []string{"setpriv", "getent", "readlink"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	const nobody = 65534
	if err := exec.CommandContext(t.Context(), "getent", "passwd", "65534").Run(); err != nil {
		t.Skip("no account for nobody")
	}
	root := t.TempDir()
	for _, d := range []string{filepath.Dir(root), root} {
		if err := os.Chmod(d, 0o755); err != nil { //nolint:gosec // a test folder
			t.Fatal(err)
		}
	}
	home := filepath.Join(root, "home", "u")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{home, filepath.Dir(home)} {
		if err := os.Chown(d, nobody, nobody); err != nil {
			t.Fatal(err)
		}
	}
	keys := filepath.Join(home, "authorized_keys")
	plain := filepath.Join(home, "plain")
	for _, p := range []string{keys, plain} {
		if err := os.WriteFile(p, []byte("ssh-ed25519 KEY u\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(p, nobody, nobody); err != nil {
			t.Fatal(err)
		}
	}
	secret := []byte("root:$6$SECRETHASH:0:0\n")
	victim := filepath.Join(root, "victim")
	if err := os.WriteFile(victim, secret, 0o600); err != nil {
		t.Fatal(err)
	}
	// A base64 that swaps the file for the link right before it reads.
	realB64, err := exec.LookPath("base64")
	if err != nil {
		t.Skip("base64 is not installed")
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	fake := "#!/bin/sh\nfor a; do t=$a; done\nif [ \"$t\" = '" + keys + "' ]; then mv \"$t\" \"$t.away\"; ln -s '" + victim + "' \"$t\"; fi\nexec '" + realB64 + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "base64"), []byte(fake), 0o755); err != nil { //nolint:gosec // a fake tool in a test folder
		t.Fatal(err)
	}

	set := builtinKinds(t)
	script, err := ContentScript(testPass, set.Helpers(), 0, []string{keys, plain})
	if err != nil {
		t.Fatal(err)
	}
	out := runScript(t, "sh", append([]byte("PATH="+bin+":$PATH\n"), script...))
	if enc := base64.StdEncoding.EncodeToString(secret); bytes.Contains(out, []byte(enc[:16])) {
		t.Error("the root file's content was read through the swapped link")
	}
	if enc := base64.StdEncoding.EncodeToString([]byte("ssh-ed25519 KEY u\n")); !bytes.Contains(out, []byte(enc)) {
		t.Error("the user's own file was not read")
	}
}

// The content read decides who may open the files of a folder once per
// folder when root reads them itself or they are refused: a second file
// of the same folder runs no stat, and a refused folder refuses each of
// its files with the same message.
func TestContentDecidesOncePerFolder(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("the folder rule applies to root")
	}
	for _, tool := range []string{"readlink", "stat"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	root := t.TempDir()
	for _, d := range []string{filepath.Dir(root), root} {
		if err := os.Chmod(d, 0o755); err != nil { //nolint:gosec // a test folder
			t.Fatal(err)
		}
	}
	safe := filepath.Join(root, "safe")
	open := filepath.Join(root, "open")
	var paths []string
	for dir, mode := range map[string]os.FileMode{safe: 0o755, open: 0o777} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"a", "b", "c"} {
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, []byte(name+"\n"), 0o644); err != nil { //nolint:gosec // a test file
				t.Fatal(err)
			}
			paths = append(paths, p)
		}
	}
	// A stat that counts its runs.
	realStat, _ := exec.LookPath("stat")
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	count := filepath.Join(root, "count")
	fake := "#!/bin/sh\necho x >>'" + count + "'\nexec '" + realStat + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "stat"), []byte(fake), 0o755); err != nil { //nolint:gosec // a fake tool in a test folder
		t.Fatal(err)
	}

	set := builtinKinds(t)
	script, err := ContentScript(testPass, set.Helpers(), 0, paths)
	if err != nil {
		t.Fatal(err)
	}
	out := runScript(t, "sh", append([]byte("PATH="+bin+":$PATH\n"), script...))
	got, err := ReadContent(t.Context(), bytes.NewReader(out), testPass, wantAll(paths), wire.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]string{}
	for _, e := range got.Errors {
		refused[e.Scope] = e.Message
	}
	for _, name := range []string{"a", "b", "c"} {
		if c := got.Files[filepath.Join(safe, name)]; string(c) != name+"\n" {
			t.Errorf("%s in the safe folder: got %q", name, c)
		}
		if m := refused[filepath.Join(open, name)]; m != "not read: a folder every user can change: "+open {
			t.Errorf("%s in the open folder: message %q", name, m)
		}
	}
	runs, err := os.ReadFile(count) //nolint:gosec // a file in the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(runs, []byte("x")); n != 2 {
		t.Errorf("stat ran %d times for two folders, want 2", n)
	}
}

func wantAll(paths []string) map[string]int64 {
	out := map[string]int64{}
	for _, p := range paths {
		out[p] = 1 << 20
	}
	return out
}

// A decision to read as the user who can change the folder is taken for
// each file, never kept: the second file of a user's folder is read as
// that user too.
func TestContentReadsEachFileOfAUserFolderAsItsOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("acting as another user needs root")
	}
	for _, tool := range []string{"setpriv", "getent", "readlink"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	const nobody = 65534
	root := t.TempDir()
	for _, d := range []string{filepath.Dir(root), root} {
		if err := os.Chmod(d, 0o755); err != nil { //nolint:gosec // a test folder
			t.Fatal(err)
		}
	}
	home := filepath.Join(root, "u")
	if err := os.Mkdir(home, 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	if err := os.Chown(home, nobody, nobody); err != nil {
		t.Fatal(err)
	}
	own, other := filepath.Join(home, "a"), filepath.Join(home, "b")
	if err := os.WriteFile(own, []byte("a\n"), 0o644); err != nil { //nolint:gosec // a test file
		t.Fatal(err)
	}
	if err := os.Chown(own, nobody, nobody); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("root only\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	set := builtinKinds(t)
	script, err := ContentScript(testPass, set.Helpers(), 0, []string{own, other})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadContent(t.Context(), bytes.NewReader(runScript(t, "sh", script)), testPass, wantAll([]string{own, other}), wire.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Files[own]) != "a\n" {
		t.Errorf("the user's own file: got %q", got.Files[own])
	}
	if c, ok := got.Files[other]; ok {
		t.Errorf("a root file in the user's folder was read as root: %q", c)
	}
}

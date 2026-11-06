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

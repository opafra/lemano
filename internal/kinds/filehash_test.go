// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// In a folder an ordinary user can change, the File step hashes files
// as that user: a file only the user can read gets its hash, and a file
// only root can read there gets none, with a reason. Files in root's
// folders are hashed as before.
func TestFileHashInAUserFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the steps target Linux")
	}
	if os.Geteuid() != 0 {
		t.Skip("acting as another user needs root")
	}
	const nobody = 65534
	tools := append([]string{"setpriv", "getent"}, basicTools...)
	for _, name := range []string{"setpriv", "getent"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed", name)
		}
	}
	if err := exec.CommandContext(t.Context(), "getent", "passwd", "65534").Run(); err != nil {
		t.Skip("no account for nobody")
	}
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, ok := set.Get("File")
	if !ok {
		t.Fatal("no File kind")
	}

	root := t.TempDir()
	for _, d := range []string{filepath.Dir(root), root} {
		if err := os.Chmod(d, 0o755); err != nil { //nolint:gosec // a test folder
			t.Fatal(err)
		}
	}
	write := func(p, content string, mode os.FileMode, uid int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // a test folder
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(p, uid, uid); err != nil {
			t.Fatal(err)
		}
	}
	user := filepath.Join(root, "etc", "app")
	write(filepath.Join(root, "etc", "plain.conf"), "plain\n", 0o600, 0)
	write(filepath.Join(user, "mine.conf"), "mine\n", 0o400, nobody)
	write(filepath.Join(user, "root.conf"), "root\n", 0o600, 0)
	write(filepath.Join(user, "sub", "deep.conf"), "deep\n", 0o400, nobody)
	// A root folder inside the user's folder stays in the user's walk: a
	// file anyone can read there is hashed, one only root can read is not.
	write(filepath.Join(user, "rootsub", "pub.conf"), "pub\n", 0o644, 0)
	write(filepath.Join(user, "rootsub", "secret.conf"), "secret\n", 0o600, 0)
	for _, d := range []string{user, filepath.Join(user, "sub")} {
		if err := os.Chown(d, nobody, nobody); err != nil {
			t.Fatal(err)
		}
	}
	// Inside the user's folder, a folder every user may write to and one
	// whose group holds another account need their own decision: both
	// are refused, and their files get no hash.
	write(filepath.Join(user, "open", "o.conf"), "o\n", 0o644, nobody)
	write(filepath.Join(user, "shared", "s.conf"), "s\n", 0o644, nobody)
	for d, mode := range map[string]os.FileMode{"open": 0o757, "shared": 0o775} {
		p := filepath.Join(user, d)
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		gid := nobody
		if d == "shared" {
			gid = 1 // the daemon group, whose member is the daemon account
		}
		if err := os.Chown(p, nobody, gid); err != nil {
			t.Fatal(err)
		}
	}

	bin := t.TempDir()
	for _, name := range tools {
		if p, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(p, filepath.Join(bin, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "set -eu\n"+set.Helpers()+"\n"+k.ReadScript) //nolint:gosec // the embedded step under test
	cmd.Env = []string{"PATH=" + bin, "LC_ALL=C", "LEMANO_KIND=File", "LEMANO_OP=discover", "LEMANO_ROOT=" + root}
	// The step runs in a folder only root may enter, as in a login
	// user's home: what runs as the user must not depend on it.
	cmd.Dir = t.TempDir()
	if err := os.Chmod(cmd.Dir, 0o700); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("step failed: %v", err)
	}
	got := parseStepOutput(t, k, out)
	hashes := map[string]any{}
	for _, o := range got.Objects {
		hashes[o.ID] = o.Status["sha256"]
	}
	errs := map[string]string{}
	for _, e := range got.Errors {
		errs[e.Scope] = e.Message
	}
	sum := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:])
	}
	for p, content := range map[string]string{
		"/etc/plain.conf": "plain\n", "/etc/app/mine.conf": "mine\n", "/etc/app/sub/deep.conf": "deep\n",
		"/etc/app/rootsub/pub.conf": "pub\n",
	} {
		if hashes[p] != sum(content) {
			t.Errorf("%s: sha256 %v, want %s (errors %q)", p, hashes[p], sum(content), errs[p])
		}
	}
	for _, p := range []string{"/etc/app/root.conf", "/etc/app/rootsub/secret.conf"} {
		if h := hashes[p]; h != nil {
			t.Errorf("%s in a user folder hashed by root: %v", p, h)
		}
		if want := "not read: the user who can change its folder cannot read it"; errs[p] != want {
			t.Errorf("%s error %q, want %q", p, errs[p], want)
		}
	}
	for p, want := range map[string]string{
		"/etc/app/open/o.conf":   "not read: a folder every user can change: /etc/app/open",
		"/etc/app/shared/s.conf": "not read: a folder a group of users can change: /etc/app/shared",
	} {
		if h := hashes[p]; h != nil {
			t.Errorf("%s hashed in a folder no single account may act in: %v", p, h)
		}
		if errs[p] != want {
			t.Errorf("%s error %q, want %q", p, errs[p], want)
		}
	}
}

// A folder no single account may act in (two users' folders on the
// way) leaves its files without a hash, each listed with the reason.
func TestFileHashRefusedFolder(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("acting as another user needs root on Linux")
	}
	for _, name := range []string{"setpriv", "getent"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s is not installed", name)
		}
	}
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("File")
	root := t.TempDir()
	for _, d := range []string{filepath.Dir(root), root} {
		if err := os.Chmod(d, 0o755); err != nil { //nolint:gosec // a test folder
			t.Fatal(err)
		}
	}
	dir := filepath.Join(root, "etc", "a", "b")
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // a test folder
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.conf"), []byte("x\n"), 0o644); err != nil { //nolint:gosec // a test file
		t.Fatal(err)
	}
	if err := os.Chown(filepath.Join(root, "etc", "a"), 65534, 65534); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, 1, 1); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	for _, name := range append([]string{"setpriv", "getent"}, basicTools...) {
		if p, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(p, filepath.Join(bin, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", "set -eu\n"+set.Helpers()+"\n"+k.ReadScript) //nolint:gosec // the embedded step under test
	cmd.Env = []string{"PATH=" + bin, "LC_ALL=C", "LEMANO_KIND=File", "LEMANO_OP=discover", "LEMANO_ROOT=" + root}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("step failed: %v", err)
	}
	got := parseStepOutput(t, k, out)
	for _, o := range got.Objects {
		if o.ID == "/etc/a/b/f.conf" && o.Status["sha256"] != nil {
			t.Errorf("hashed in a refused folder: %v", o.Status["sha256"])
		}
	}
	found := false
	for _, e := range got.Errors {
		if e.Scope == "/etc/a/b/f.conf" {
			found = true
			if e.Message != "not read: folders of different users: /etc/a/b" {
				t.Errorf("error %q", e.Message)
			}
		}
	}
	if !found {
		t.Error("no error for the file in a refused folder")
	}
}

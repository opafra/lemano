// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// --out-dir writes the document and the files it names below the folder,
// readable by their owner alone, and never anything outside it.
func TestStatePullOutDir(t *testing.T) {
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	dir := filepath.Join(t.TempDir(), "decl")
	fc := &fakeClient{t: t, declare: func(v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error) {
		d := sampleDeclaration()
		d.Files = map[string][]byte{"files/etc/app/app.conf": []byte("a=1\n")}
		return d, nil
	}}
	code, out, stderr := run(t, fc, "state", "pull", "web-07", "--out-dir", dir)
	if code != ExitOK || out != "" || stderr != "" {
		t.Fatalf("exit code %d, stdout %q, stderr %q; want nothing printed", code, out, stderr)
	}
	for _, c := range []struct {
		path string
		mode os.FileMode
	}{
		{dir, 0o700}, {filepath.Join(dir, "files"), 0o700}, {filepath.Join(dir, "files/etc/app"), 0o700},
		{filepath.Join(dir, "web-07.yaml"), 0o600}, {filepath.Join(dir, "files/etc/app/app.conf"), 0o600},
	} {
		if fi, err := os.Stat(c.path); err != nil || fi.Mode().Perm() != c.mode {
			t.Errorf("%s: %v, %v; want mode %v", c.path, fi, err, c.mode)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "files/etc/app/app.conf")); err != nil || string(b) != "a=1\n" { //nolint:gosec // G304: a file of this test's own folder
		t.Errorf("file = %q, %v", b, err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".*"))
	if len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}

	escape := filepath.Join("..", "escaped")
	bad := &fakeClient{t: t, declare: func(v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error) {
		d := sampleDeclaration()
		d.Files = map[string][]byte{escape: []byte("x")}
		return d, nil
	}}
	if code, _, _ := run(t, bad, "state", "pull", "web-07", "--out-dir", dir); code == ExitOK {
		t.Error("a path outside the folder was written")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escaped")); err == nil {
		t.Error("a file was written outside the folder")
	}
}

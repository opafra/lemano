// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// --out prints nothing else, writes the format -o selects, and replaces
// the file atomically with a mode of 0600, whatever the umask and the
// mode of the file it replaces.
func TestStatePullOut(t *testing.T) {
	old := syscall.Umask(0o022)
	defer syscall.Umask(old)
	dir := t.TempDir()
	name := filepath.Join(dir, "web-07.yaml")
	var req v1alpha1.DeclarationRequest
	code, out, stderr := run(t, stateClient(t, &req), "state", "pull", "web-07", "--out", name)
	if code != ExitOK || out != "" || stderr != "" {
		t.Fatalf("exit code %d, stdout %q, stderr %q; want nothing printed", code, out, stderr)
	}
	b, err := os.ReadFile(name) //nolint:gosec // G304: a file of this test's own folder
	if err != nil || !strings.HasPrefix(string(b), "# Declaration of the") {
		t.Fatalf("file = %q, %v; want YAML", b, err)
	}
	if fi, err := os.Stat(name); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("new file mode = %v, %v; want 0600 under umask 022", fi.Mode(), err)
	}

	// An existing file, readable by others, is replaced by a new file.
	if err := os.Chmod(name, 0o644); err != nil { //nolint:gosec // G302: the mode under test
		t.Fatal(err)
	}
	before, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	code, out, stderr = run(t, stateClient(t, &req), "state", "pull", "web-07", "--out", name, "-o", "json")
	if code != ExitOK || out != "" || stderr != "" {
		t.Fatalf("exit code %d, stdout %q, stderr %q; want nothing printed", code, out, stderr)
	}
	after, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Error("the file was written in place: a reader could see it half written")
	}
	if after.Mode().Perm() != 0o600 {
		t.Errorf("replaced file mode = %v, want 0600", after.Mode().Perm())
	}
	b, err = os.ReadFile(name) //nolint:gosec // G304: a file of this test's own folder
	if err != nil || !json.Valid(b) {
		t.Errorf("file = %q, %v; want the JSON document", b, err)
	}
	left, err := filepath.Glob(filepath.Join(dir, ".*"))
	if err != nil || len(left) != 0 {
		t.Errorf("temporary files left behind: %v, %v", left, err)
	}
}

// A failure leaves an existing file as it was and nothing next to it.
func TestStatePullOutKeepsFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "state.yaml")
	if err := os.WriteFile(name, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fc := &fakeClient{t: t, declare: func(v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error) {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonNotFound, Message: "target web-07: not found: it has not been discovered"}
	}}
	if code, _, _ := run(t, fc, "state", "pull", "web-07", "--out", name); code == ExitOK {
		t.Fatal("exit code 0 for a missing target")
	}
	if b, err := os.ReadFile(name); err != nil || string(b) != "old\n" { //nolint:gosec // G304: a file of this test's own folder
		t.Errorf("file = %q, %v; want it unchanged", b, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("folder = %v, %v; want only the file", entries, err)
	}
}

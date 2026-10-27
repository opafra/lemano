// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A new file gets the mode a shell redirect gives it, 0666 less the
// umask; an existing one keeps its mode, as with a redirect.
func TestWriteFileAtomicMode(t *testing.T) {
	old := syscall.Umask(0o027)
	defer syscall.Umask(old)
	dir := t.TempDir()
	fresh := filepath.Join(dir, "fresh.json")
	if err := writeFileAtomic(fresh, []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(fresh); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("new file mode = %v, %v; want 0640 under umask 027", fi.Mode(), err)
	}
	if err := os.Chmod(fresh, 0o604); err != nil { //nolint:gosec // G302: the mode under test, readable by others
		t.Fatal(err)
	}
	if err := writeFileAtomic(fresh, []byte("{\"a\":1}\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(fresh); err != nil || fi.Mode().Perm() != 0o604 {
		t.Errorf("replaced file mode = %v, %v; want 0604 kept", fi.Mode(), err)
	}
}

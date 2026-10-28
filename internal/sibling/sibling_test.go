// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package sibling

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// writeProgram writes an executable shell script named lemano-name into dir.
func writeProgram(t *testing.T, dir, name, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test programs are shell scripts")
	}
	p := filepath.Join(dir, Prefix+name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil { //nolint:gosec // G306: a test program must be executable
		t.Fatal(err)
	}
	return p
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"ansible": true, "a1": true, "0": true, strings.Repeat("a", 32): true,
		"": false, "Ansible": false, "a-b": false, "a_b": false, "a.b": false, "../x": false, "a/b": false,
		"a b": false, strings.Repeat("a", 33): false, "é": false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestMissingSiblingNamesTheFolderAndMatchesErrNotFound(t *testing.T) {
	dir := t.TempDir()
	_, err := Path(dir, "ansible")
	var nf *NotFoundError
	if !errors.As(err, &nf) || !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"lemano-ansible", dir, "never searched for on PATH"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

// A program of the right name on PATH is never run: only the folder of
// lemano is looked in.
func TestPathIsNeverSearched(t *testing.T) {
	onPath, folder := t.TempDir(), t.TempDir()
	marker := filepath.Join(onPath, "ran")
	writeProgram(t, onPath, "evil", "echo ran > '"+marker+"'")
	t.Setenv("PATH", onPath+string(os.PathListSeparator)+os.Getenv("PATH"))

	if _, err := Path(folder, "evil"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Path found it: %v", err)
	}
	if _, err := Run(folder, "evil", nil, Streams{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Run = %v, want ErrNotFound", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the program on PATH ran")
	}
}

func TestOnlyExecutableRegularFilesAreSiblings(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Skip("no execute bit")
	}
	if err := os.WriteFile(filepath.Join(dir, "lemano-plain"), []byte("x"), 0o644); err != nil { //nolint:gosec // G306: a file that is not executable, on purpose
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "lemano-folder"), 0o755); err != nil { //nolint:gosec // G301: a folder, on purpose
		t.Fatal(err)
	}
	for _, name := range []string{"plain", "folder"} {
		if _, err := Path(dir, name); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Path(dir, "Bad-Name"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("an invalid name: %v", err)
	}
}

func TestRunPassesStreamsArgumentsAndExitCode(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, dir, "echo", `printf 'args:'; for a in "$@"; do printf ' [%s]' "$a"; done; echo
cat
echo oops >&2
exit 7`)
	var out, errOut bytes.Buffer
	code, err := Run(dir, "echo", []string{"one", "two words"}, Streams{In: strings.NewReader("from stdin\n"), Out: &out, Err: &errOut})
	if err != nil || code != 7 {
		t.Fatalf("code %d, err %v", code, err)
	}
	if got := out.String(); got != "args: [one] [two words]\nfrom stdin\n" {
		t.Errorf("stdout = %q", got)
	}
	if errOut.String() != "oops\n" {
		t.Errorf("stderr = %q", errOut.String())
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()
	writeProgram(t, dir, "zeta", "true")
	writeProgram(t, dir, "ansible", "true")
	writeProgram(t, dir, "Bad", "true")
	if err := os.WriteFile(filepath.Join(dir, "other"), []byte("x"), 0o755); err != nil { //nolint:gosec // G306: not a sibling, by name
		t.Fatal(err)
	}
	if got := List(dir); !slices.Equal(got, []string{"ansible", "zeta"}) {
		t.Errorf("List = %v", got)
	}
	if List(filepath.Join(dir, "none")) != nil {
		t.Error("a missing folder lists something")
	}
}

func TestFolderIsWhereTheExecutableReallyIs(t *testing.T) {
	folder, err := Folder()
	if err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	resolved, _ := filepath.EvalSymlinks(exe)
	if folder != filepath.Dir(resolved) {
		t.Errorf("Folder = %q, want %q", folder, filepath.Dir(resolved))
	}
}

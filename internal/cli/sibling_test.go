// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func program(t *testing.T, dir, name, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the test programs are shell scripts")
	}
	if err := os.WriteFile(filepath.Join(dir, "lemano-"+name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil { //nolint:gosec // G306: a test program must be executable
		t.Fatal(err)
	}
}

func runIn(t *testing.T, dir, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), args, Options{
		Version: "v9", Stdin: strings.NewReader(stdin), Stdout: &stdout, Stderr: &stderr,
		Getenv: func(string) string { return "" }, SiblingDir: dir,
		NewClient: nil,
	})
	return code, stdout.String(), stderr.String()
}

func TestSiblingGetsArgumentsStreamsAndKeepsItsExitCode(t *testing.T) {
	dir := t.TempDir()
	program(t, dir, "demo", `printf 'args:'; for a in "$@"; do printf ' [%s]' "$a"; done; echo
cat
echo oops >&2
exit 3`)
	code, stdout, stderr := runIn(t, dir, "input\n", "demo", "import", "-i", "hosts", "--flag")
	if code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
	if want := "args: [import] [-i] [hosts] [--flag]\ninput\n"; stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
	if stderr != "oops\n" {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestMissingSiblingIsAnUnknownCommandThatNamesTheFolder(t *testing.T) {
	dir := t.TempDir()
	code, stdout, stderr := runIn(t, dir, "", "frobnicate", "x")
	if code != ExitUsage || stdout != "" {
		t.Errorf("exit %d, stdout %q", code, stdout)
	}
	for _, want := range []string{`unknown command "frobnicate"`, "lemano-frobnicate", dir, "PATH"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

// The core runs a sibling from its own folder only. A program with the
// right name on PATH is not run.
func TestSiblingIsNotSearchedOnPath(t *testing.T) {
	onPath, dir := t.TempDir(), t.TempDir()
	marker := filepath.Join(onPath, "ran")
	program(t, onPath, "demo", "echo ran > '"+marker+"'")
	t.Setenv("PATH", onPath+string(os.PathListSeparator)+os.Getenv("PATH"))
	code, _, stderr := runIn(t, dir, "", "demo")
	if code != ExitUsage || !strings.Contains(stderr, "unknown command") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the program on PATH ran")
	}
}

// A built-in command is never replaced by a sibling of the same name, and
// a name that cannot be a sibling's is not looked for.
func TestBuiltInCommandsAndBadNamesAreNotSiblings(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	for _, name := range []string{"version", "discover", "target", "Version"} {
		program(t, dir, name, "echo ran > '"+marker+"'")
	}
	if code, stdout, _ := runIn(t, dir, "", "version"); code != ExitOK || !strings.Contains(stdout, "v9") {
		t.Errorf("version: exit %d, stdout %q", code, stdout)
	}
	for _, args := range [][]string{{"Version"}, {"../demo"}, {"a-b"}} {
		if code, _, _ := runIn(t, dir, "", args...); code != ExitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a program replaced a built-in command, or ran for a bad name")
	}
}

func TestHelpListsTheSiblingsFound(t *testing.T) {
	dir := t.TempDir()
	program(t, dir, "zeta", "true")
	program(t, dir, "ansible", "true")
	_, stdout, _ := runIn(t, dir, "", "--help")
	if !strings.Contains(stdout, "run as lemano NAME ...: ansible, zeta") {
		t.Errorf("help lacks the siblings:\n%s", stdout)
	}
	_, stdout, _ = runIn(t, t.TempDir(), "", "--help")
	if strings.Contains(stdout, "installed beside lemano") {
		t.Errorf("help lists siblings of an empty folder:\n%s", stdout)
	}
}

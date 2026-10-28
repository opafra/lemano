// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestSiblingRunsFromTheInstallFolder checks the built binary: the
// Ansible integration is reached as "lemano ansible", with its exit code
// and its standard output, and is listed by the help.
func TestSiblingRunsFromTheInstallFolder(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	help := e.expect(0, "--help")
	if !strings.Contains(help.output(), "run as lemano NAME ...: ansible") {
		t.Errorf("the help does not list the sibling:\n%s", help.output())
	}
	r := e.expect(0, "ansible", "import", "--help")
	if !strings.Contains(r.Stdout, "lemano ansible import [-i INVENTORY]") {
		t.Errorf("stdout = %q", r.Stdout)
	}
	// The exit code of the program is the one of the command.
	if r := e.run("ansible", "import", "--prune"); r.Code != 2 {
		t.Errorf("a usage error exits %d, want 2", r.Code)
	}
	// The old form is gone.
	if r := e.run("target", "import", "ansible"); r.Code != 2 {
		t.Errorf("target import exits %d, want 2", r.Code)
	}
}

// TestSiblingIsNeverTakenFromPath copies the binary alone to a folder: the
// integration that sits beside the original, which is on PATH, is not run.
func TestSiblingIsNeverTakenFromPath(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("no executable bit")
	}
	e := newEnv(t)
	alone := t.TempDir()
	data, err := os.ReadFile(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(alone, "lemano")
	if err := os.WriteFile(copied, data, 0o755); err != nil { //nolint:gosec // G306: a program must be executable
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), copied, "ansible", "import", "--help") //nolint:gosec // a copy of the binary this package built
	cmd.Dir = e.home
	cmd.Env = []string{"HOME=" + e.home, "PATH=" + filepath.Dir(binaryPath) + string(os.PathListSeparator) + os.Getenv("PATH")}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("err = %v, stdout %q, stderr %q", err, stdout.String(), stderr.String())
	}
	for _, want := range []string{`unknown command "ansible"`, "lemano-ansible", alone} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr.String())
		}
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q", stdout.String())
	}
}

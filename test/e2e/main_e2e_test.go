// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

const (
	// binaryEnv names a binary to test instead of one built on the fly.
	binaryEnv = "LEMANO_BINARY"
	// repoRoot is the repository root, seen from this package.
	repoRoot = "../.."
)

var (
	// binaryPath is the lemano binary every test runs. TestMain sets it.
	binaryPath string
	// scratchDir holds what all the tests share and nothing writes to twice:
	// the binary and the private copies of the lab's key. TestMain removes it.
	scratchDir string
)

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	dir, err := os.MkdirTemp("", "lemano-e2e-")
	if err != nil {
		return fail("make a scratch folder: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	scratchDir = dir

	if binaryPath, err = prepareBinary(dir); err != nil {
		return fail("%v", err)
	}
	return m.Run()
}

func fail(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "e2e: "+format+"\n", args...)
	return 1
}

// prepareBinary returns the binary to test: the one LEMANO_BINARY names (the
// programs installed beside it, such as lemano-ansible, are run from its
// folder), or
// one built from this checkout as a static binary, as a release is, with the
// programs that go with it in the same folder.
func prepareBinary(dir string) (string, error) {
	if given := os.Getenv(binaryEnv); given != "" {
		abs, err := filepath.Abs(given)
		if err != nil {
			return "", fmt.Errorf("locate %s=%q: %w", binaryEnv, given, err)
		}
		info, err := os.Stat(abs) //nolint:gosec // the binary the person running the tests names
		if err != nil || info.IsDir() {
			return "", fmt.Errorf("%s=%q is not a file", binaryEnv, given)
		}
		return abs, nil
	}

	root, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", fmt.Errorf("locate the repository root: %w", err)
	}
	out := filepath.Join(dir, "lemano")
	for _, program := range []struct{ out, pkg string }{{out, "./cmd/lemano"}, {filepath.Join(dir, "lemano-ansible"), "./cmd/lemano-ansible"}} {
		if err := buildProgram(root, program.out, program.pkg); err != nil {
			return "", err
		}
	}
	return out, nil
}

// buildProgram builds one package of this checkout as a static binary.
func buildProgram(root, out, pkg string) error {
	cmd := exec.Command("go", "build", "-trimpath", "-o", out, pkg) //nolint:gosec // fixed arguments; the output path is in our own scratch folder
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build %s in %s: %w\n%s", pkg, root, err, output.String())
	}
	return nil
}

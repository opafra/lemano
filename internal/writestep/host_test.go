// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// host is a directory tree the write step runs against, with fake tools in
// front of the system's on the PATH. The tests run the real script with the
// system's shell; the lab's end-to-end tests run it on real hosts.
type host struct {
	t *testing.T
	// root holds the files the tests write; bin the fake tools; log the
	// calls they record.
	root, bin, log string
	trialDir       string
	systemdDir     string
	unitDir        string
	env            []string
	// asUser, when not zero, runs the step as that user, to see what it
	// does without root.
	asUser int
}

// becomeUser hands the tree to an ordinary user and runs the step as it.
// It skips the test when that cannot be done.
func (h *host) becomeUser() {
	h.t.Helper()
	if !isRoot() {
		return
	}
	if _, err := exec.LookPath("setpriv"); err != nil {
		h.t.Skip("setpriv is not installed")
	}
	const nobody = 65534
	// The folder above the tree is root's, with mode 0700.
	if err := os.Chmod(filepath.Dir(h.root), 0o755); err != nil { //nolint:gosec // a test folder
		h.t.Fatal(err)
	}
	err := filepath.WalkDir(h.root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, nobody, nobody) //nolint:gosec // a folder this test made
	})
	if err != nil {
		h.t.Fatal(err)
	}
	h.asUser = nobody
}

func newHost(t *testing.T) *host {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the write step runs on Linux hosts")
	}
	for _, tool := range []string{"sha256sum", "base64", "stat", "chown", "chmod", "ln", "mv", "sync"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	root := t.TempDir()
	h := &host{
		t: t, root: root, bin: filepath.Join(root, "bin"), log: filepath.Join(root, "calls.log"),
		trialDir:   filepath.Join(root, "var", "lib", "lemano", "trial"),
		systemdDir: filepath.Join(root, "run-systemd"),
		unitDir:    filepath.Join(root, "etc-systemd"),
	}
	for _, d := range []string{h.bin, filepath.Join(root, "etc")} {
		if err := os.MkdirAll(d, 0o755); err != nil { //nolint:gosec // a test folder
			t.Fatal(err)
		}
	}
	h.env = append(os.Environ(), "PATH="+h.bin+":"+os.Getenv("PATH"), "CALLS="+h.log)
	return h
}

// isRoot reports whether the tests can change owners and arm trials.
func isRoot() bool { return os.Geteuid() == 0 }

// owner returns an owner and a group the test can give a file.
func (h *host) owner() (string, string) {
	if h.asUser != 0 {
		return strconv.Itoa(h.asUser), strconv.Itoa(h.asUser)
	}
	return strconv.Itoa(os.Getuid()), strconv.Itoa(os.Getgid())
}

// fake installs a tool in front of the real ones.
func (h *host) fake(name, body string) {
	h.t.Helper()
	p := filepath.Join(h.bin, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil { //nolint:gosec // a fake tool in a test folder
		h.t.Fatal(err)
	}
}

// path returns a path under the test tree.
func (h *host) path(elem ...string) string {
	return filepath.Join(append([]string{h.root}, elem...)...)
}

func (h *host) write(p string, content []byte, mode os.FileMode) string {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // a test folder
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, content, mode); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		h.t.Fatal(err)
	}
	return sum(content)
}

func (h *host) read(p string) string {
	h.t.Helper()
	b, err := os.ReadFile(p) //nolint:gosec // a test file
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

func (h *host) calls() string {
	b, err := os.ReadFile(h.log)
	if err != nil {
		return ""
	}
	return string(b)
}

func (h *host) mode(p string) string {
	h.t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		h.t.Fatal(err)
	}
	return strconv.FormatUint(uint64(fi.Mode().Perm()), 8)
}

// leftovers lists the temporary files the step left beside targets.
func (h *host) leftovers() []string {
	var out []string
	_ = filepath.WalkDir(h.root, func(p string, _ os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(filepath.Base(p), ".lemano-") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func (h *host) request(changes ...Change) Request {
	return Request{Changes: changes, trialDir: h.trialDir, systemdDir: h.systemdDir, unitDir: h.unitDir}
}

// run sends a script to the shell, as the connector does, and returns the
// parsed answers, the raw output and standard error.
func (h *host) run(shell string, script []byte) (*Result, string, string) {
	h.t.Helper()
	name, args := shell, []string{"-s"}
	if h.asUser != 0 {
		name = "setpriv"
		args = []string{"--reuid=" + strconv.Itoa(h.asUser), "--regid=" + strconv.Itoa(h.asUser), "--clear-groups", shell, "-s"}
	}
	cmd := exec.CommandContext(h.t.Context(), name, args...) //nolint:gosec // the shell under test
	cmd.Env = h.env
	cmd.Stdin = bytes.NewReader(script)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		h.t.Fatalf("%s -s: %v\nstdout: %s\nstderr: %s", shell, err, out.String(), errb.String())
	}
	res, err := ParseResult(bytes.NewReader(out.Bytes()))
	if err != nil {
		h.t.Fatalf("%v\nstdout: %s\nstderr: %s", err, out.String(), errb.String())
	}
	return res, out.String(), errb.String()
}

// apply runs a request and checks the answers belong to it.
func (h *host) apply(shell string, r Request) *Result {
	h.t.Helper()
	script, err := Script(r)
	if err != nil {
		h.t.Fatal(err)
	}
	res, _, stderr := h.run(shell, script)
	if err := res.Check(r); err != nil {
		h.t.Fatalf("%v (stderr: %s)", err, stderr)
	}
	return res
}

// entry runs the confirm or undo script of a trial.
func (h *host) entry(shell, fn, id string) Answer {
	h.t.Helper()
	script, err := entryScript(Request{trialDir: h.trialDir, systemdDir: h.systemdDir, unitDir: h.unitDir}, id, fn)
	if err != nil {
		h.t.Fatal(err)
	}
	res, _, stderr := h.run(shell, script)
	if len(res.Answers) != 1 {
		h.t.Fatalf("%d answers (stderr: %s, notes: %v)", len(res.Answers), stderr, res.Notes)
	}
	return res.Answers[0]
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// shells are the shells the tests run the step with: sh (dash on Debian,
// bash elsewhere) and bash, which is sh on the RHEL family.
func shells(t *testing.T) []string {
	t.Helper()
	out := []string{"sh"}
	if _, err := exec.LookPath("bash"); err == nil {
		out = append(out, "bash")
	}
	return out
}

// eachShell runs fn as a subtest for each shell.
func eachShell(t *testing.T, fn func(t *testing.T, shell string)) {
	t.Helper()
	for _, sh := range shells(t) {
		t.Run(sh, func(t *testing.T) { fn(t, sh) })
	}
}

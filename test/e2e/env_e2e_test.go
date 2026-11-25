// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// runTimeout bounds one run of the binary. Nothing in these tests should
// take minutes; a run that does is stuck.
const runTimeout = 3 * time.Minute

// result is what one run of the binary produced.
type result struct {
	Code   int
	Stdout string
	Stderr string
}

// output is standard output and standard error together.
func (r result) output() string { return r.Stdout + r.Stderr }

// env is the world one test runs the binary in: its own home and XDG
// folders, so its own store, key file and known_hosts file, and its own
// folder of target files. Nothing leaks in from the environment of the
// person running the tests (an SSH agent, a LEMANO_* variable).
type env struct {
	t *testing.T
	// home is the working directory and HOME of every run.
	home string
	// configHome and dataHome are XDG_CONFIG_HOME and XDG_DATA_HOME.
	configHome, dataHome string
	// targetsDir holds the target files the test writes.
	targetsDir string
	// vars are extra KEY=VALUE environment entries for every run.
	vars []string

	mu         sync.Mutex
	transcript strings.Builder
}

// newEnv makes an empty world for t.
func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvAt(t, t.TempDir())
}

// newEnvAt makes an empty world for t in the existing folder root.
func newEnvAt(t *testing.T, root string) *env {
	t.Helper()
	e := &env{
		t:          t,
		home:       filepath.Join(root, "home"),
		configHome: filepath.Join(root, "config"),
		dataHome:   filepath.Join(root, "data"),
		targetsDir: filepath.Join(root, "targets"),
	}
	for _, dir := range []string{e.home, e.configHome, e.dataHome, e.targetsDir, e.sshDir()} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatalf("make %s: %v", dir, err)
		}
	}
	// ssh reads the configuration of the account running it, whatever HOME
	// says; every run reads the test's own file instead, empty unless the
	// test writes one.
	if err := os.WriteFile(e.sshConfigPath(), nil, 0o600); err != nil {
		t.Fatalf("write %s: %v", e.sshConfigPath(), err)
	}
	e.setenv("LEMANO_SSH_CONFIG", e.sshConfigPath())
	return e
}

// keyPath, storePath and knownHostsPath are where the binary puts its files
// under the XDG folders.
func (e *env) keyPath() string { return filepath.Join(e.configHome, "lemano", "key") }

func (e *env) storePath() string { return filepath.Join(e.dataHome, "lemano", "lemano.db") }

func (e *env) knownHostsPath() string {
	return filepath.Join(e.configHome, "lemano", "known_hosts")
}

// sshDir and sshConfigPath are the test's own ssh configuration.
func (e *env) sshDir() string { return filepath.Join(e.home, ".ssh") }

func (e *env) sshConfigPath() string { return filepath.Join(e.sshDir(), "config") }

// ansibleKnownHosts is the setting every Ansible program the tests start
// gets: its ssh keeps no host keys. ssh finds the account's known_hosts
// from the password database, not from $HOME, so a run with host key
// checking off would otherwise write the lab hosts' keys into the real
// account's file, where other tests would find them.
const ansibleKnownHosts = "ANSIBLE_SSH_COMMON_ARGS=-o UserKnownHostsFile=/dev/null"

// setenv adds an environment entry to every later run.
func (e *env) setenv(name, value string) {
	e.vars = append(e.vars, name+"="+value)
}

// command builds the command for one run.
func (e *env) command(ctx context.Context, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, binaryPath, args...) //nolint:gosec // the binary this package built, with the test's own arguments
	cmd.Dir = e.home
	cmd.Env = append([]string{
		"HOME=" + e.home,
		"XDG_CONFIG_HOME=" + e.configHome,
		"XDG_DATA_HOME=" + e.dataHome,
		"PATH=" + os.Getenv("PATH"),
		"LANG=C",
		// The tests that read the text of a terminal run do not want its
		// colour; the one that does sets it back.
		"NO_COLOR=1",
		ansibleKnownHosts,
	}, e.vars...)
	// A killed command may leave a child holding its output pipes; do not
	// wait for them for ever.
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// record adds a finished run to the transcript, which the tests scan for
// values that must never appear.
func (e *env) record(args []string, r result) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fmt.Fprintf(&e.transcript, "$ lemano %s\n%s%s", strings.Join(args, " "), r.Stdout, r.Stderr)
}

// allOutput is the output of every run so far.
func (e *env) allOutput() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.transcript.String()
}

// run runs the binary to the end and returns its exit code and output.
func (e *env) run(args ...string) result {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), runTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := e.command(ctx, args)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err := cmd.Run()
	if ctx.Err() != nil {
		e.t.Fatalf("lemano %s did not finish in %s\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), runTimeout, stdout.String(), stderr.String())
	}
	r := result{Code: codeOf(e.t, err), Stdout: stdout.String(), Stderr: stderr.String()}
	e.record(args, r)
	e.t.Logf("lemano %s: exit %d in %s\n%s%s", strings.Join(args, " "), r.Code, time.Since(start).Round(100*time.Millisecond), r.Stdout, r.Stderr)
	return r
}

// expect runs the binary and fails the test unless it exits with code.
func (e *env) expect(code int, args ...string) result {
	e.t.Helper()
	r := e.run(args...)
	if r.Code != code {
		e.t.Fatalf("lemano %s: exit code %d, want %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), r.Code, code, r.Stdout, r.Stderr)
	}
	return r
}

// codeOf returns the exit code a Run or Wait error stands for.
func codeOf(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("run lemano: %v", err)
	}
	return exit.ExitCode() // -1 when a signal ended it
}

// decode parses what a run wrote to standard output as JSON.
func decode[T any](t *testing.T, r result) T {
	t.Helper()
	var v T
	if err := json.Unmarshal([]byte(r.Stdout), &v); err != nil {
		t.Fatalf("standard output is not the expected JSON: %v\nstdout:\n%s", err, r.Stdout)
	}
	return v
}

// lockedBuffer is a buffer that a running command and a test can use at the
// same time.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// proc is a run of the binary that is still going.
type proc struct {
	t      *testing.T
	args   []string
	cmd    *exec.Cmd
	stdout lockedBuffer
	stderr lockedBuffer
	done   chan struct{}
	code   int // set before done is closed
}

// start starts the binary and returns at once. The process is killed when
// the test ends if it is still running.
func (e *env) start(args ...string) *proc {
	e.t.Helper()
	p := &proc{t: e.t, args: args, done: make(chan struct{})}
	p.cmd = e.command(e.t.Context(), args)
	p.cmd.Stdout, p.cmd.Stderr = &p.stdout, &p.stderr
	if err := p.cmd.Start(); err != nil {
		e.t.Fatalf("start lemano %s: %v", strings.Join(args, " "), err)
	}
	go func() {
		defer close(p.done)
		p.code = -1
		var exit *exec.ExitError
		if err := p.cmd.Wait(); err == nil {
			p.code = 0
		} else if errors.As(err, &exit) {
			p.code = exit.ExitCode()
		}
	}()
	e.t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		<-p.done
		e.record(args, result{Code: p.code, Stdout: p.stdout.String(), Stderr: p.stderr.String()})
	})
	return p
}

// pid is the process id of the run.
func (p *proc) pid() int { return p.cmd.Process.Pid }

// running reports whether the process has not ended.
func (p *proc) running() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// kill ends the process with SIGKILL, which gives it no chance to clean up,
// and waits until it is gone.
func (p *proc) kill() {
	p.t.Helper()
	if err := p.cmd.Process.Kill(); err != nil && p.running() {
		p.t.Fatalf("kill lemano %s: %v", strings.Join(p.args, " "), err)
	}
	<-p.done
}

// itoa writes n in decimal.
func itoa(n int) string { return strconv.Itoa(n) }

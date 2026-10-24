// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

// newTestConnector returns a connector whose known hosts file lives in a
// fresh temporary directory, so tests never touch the user's files.
func newTestConnector(t *testing.T, cfg Config) *Connector {
	t.Helper()
	if cfg.KnownHostsPath == "" {
		cfg.KnownHostsPath = filepath.Join(t.TempDir(), "lemano", "known_hosts")
	}
	if cfg.LookupEnv == nil {
		cfg.LookupEnv = mapEnv(nil)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func mapEnv(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

// openTest opens a session to srv with an accepted host key and the
// authorised key file.
func openTest(t *testing.T, srv *testServer, timeouts connector.Timeouts) connector.Session {
	t.Helper()
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	tgt := srv.target("file:" + writeKeyFile(t, keys().clientPEM, 0o600))
	tgt.Timeouts = timeouts
	s, err := c.Open(context.Background(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestNewRequiresKnownHostsPath(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("New with no known hosts path succeeded")
	}
}

func TestRun(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	tests := []struct {
		name       string
		script     string
		wantStdout string
		wantStderr string
		wantStatus int
	}{
		{name: "output", script: "echo hello\necho world\n", wantStdout: "hello\nworld\n"},
		{name: "stderr and status", script: "echo out\nerr oops\nexit 3\n", wantStdout: "out\n", wantStderr: "oops\n", wantStatus: 3},
		{name: "runs under sudo", script: "whoami\n", wantStdout: "root\n"},
		{name: "empty script", script: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := openTest(t, srv, connector.Timeouts{})
			var stdout bytes.Buffer
			res, err := s.Run(context.Background(), connector.Request{Script: []byte(tt.script), Stdout: &stdout})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := string(res.Stderr); got != tt.wantStderr {
				t.Errorf("stderr = %q, want %q", got, tt.wantStderr)
			}
			if res.ExitStatus != tt.wantStatus {
				t.Errorf("exit status = %d, want %d", res.ExitStatus, tt.wantStatus)
			}
			if res.Privilege != connector.PrivilegeRoot {
				t.Errorf("privilege = %q, want root", res.Privilege)
			}
		})
	}
}

func TestPrivilege(t *testing.T) {
	tests := []struct {
		name     string
		opts     serverOptions
		mode     connector.SudoMode
		wantPriv connector.Privilege
		wantWho  string
		wantErr  error
		// The commands the server received: the probe, then the script.
		// Only these fixed strings ever reach the login shell.
		wantCmds []string
	}{
		{name: "sudo allowed", opts: serverOptions{sudoAllowed: true}, mode: connector.SudoIfPermitted,
			wantPriv: connector.PrivilegeRoot, wantWho: "root\n", wantCmds: []string{"sh -s", "sudo -n sh -s"}},
		{name: "sudo not permitted falls back to user", opts: serverOptions{}, mode: connector.SudoIfPermitted,
			wantPriv: connector.PrivilegeUser, wantWho: "user\n", wantCmds: []string{"sh -s", "sh -s"}},
		{name: "sudo required and refused", opts: serverOptions{}, mode: connector.SudoRequired,
			wantErr: connector.ErrSudoNotPermitted, wantCmds: []string{"sh -s"}},
		{name: "sudo required and allowed", opts: serverOptions{sudoAllowed: true}, mode: connector.SudoRequired,
			wantPriv: connector.PrivilegeRoot, wantWho: "root\n", wantCmds: []string{"sh -s", "sudo -n sh -s"}},
		{name: "sudo never", opts: serverOptions{sudoAllowed: true}, mode: connector.SudoNever,
			wantPriv: connector.PrivilegeUser, wantWho: "user\n", wantCmds: []string{"sh -s", "sh -s"}},
		{name: "login is root", opts: serverOptions{loginRoot: true}, mode: connector.SudoIfPermitted,
			wantPriv: connector.PrivilegeRoot, wantWho: "root\n", wantCmds: []string{"sh -s", "sh -s"}},
		{name: "login is root, sudo required", opts: serverOptions{loginRoot: true}, mode: connector.SudoRequired,
			wantPriv: connector.PrivilegeRoot, wantWho: "root\n", wantCmds: []string{"sh -s", "sh -s"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := startServer(t, tt.opts)
			s := openTest(t, srv, connector.Timeouts{})
			var stdout bytes.Buffer
			res, err := s.Run(context.Background(), connector.Request{Script: []byte("whoami\n"), Sudo: tt.mode, Stdout: &stdout})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("Run error = %v, want %v", err, tt.wantErr)
				}
			} else {
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
				if res.Privilege != tt.wantPriv {
					t.Errorf("privilege = %q, want %q", res.Privilege, tt.wantPriv)
				}
				if stdout.String() != tt.wantWho {
					t.Errorf("whoami = %q, want %q", stdout.String(), tt.wantWho)
				}
			}
			if got := srv.received(); !reflect.DeepEqual(got, tt.wantCmds) {
				t.Errorf("commands = %q, want %q", got, tt.wantCmds)
			}
		})
	}
}

// The probe runs once per session, not once per script.
func TestPrivilegeProbedOnce(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	s := openTest(t, srv, connector.Timeouts{})
	for range 3 {
		if _, err := s.Run(context.Background(), connector.Request{Script: []byte("echo x\n")}); err != nil {
			t.Fatalf("Run: %v", err)
		}
	}
	want := []string{"sh -s", "sudo -n sh -s", "sudo -n sh -s", "sudo -n sh -s"}
	if got := srv.received(); !reflect.DeepEqual(got, want) {
		t.Errorf("commands = %q, want %q", got, want)
	}
}

func TestParseProbe(t *testing.T) {
	tests := []struct {
		out     string
		want    string
		wantErr bool
	}{
		{out: "lemano-privilege:root\n", want: "root"},
		{out: "lemano-privilege:sudo\r\n", want: "sudo"},
		{out: "Welcome to web-07\nlemano-privilege:user\n", want: "user"},
		{out: "lemano-privilege:user\nmotd after\n", want: "user"},
		{out: "lemano-privilege:admin\n", wantErr: true},
		{out: "", wantErr: true},
		{out: "root\n", wantErr: true},
	}
	for _, tt := range tests {
		got, err := parseProbe([]byte(tt.out))
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("parseProbe(%q) = %q, %v; want %q, error %v", tt.out, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestLargeOutputStreams(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	s := openTest(t, srv, connector.Timeouts{})
	const size = 8 << 20
	var stdout bytes.Buffer
	res, err := s.Run(context.Background(), connector.Request{Script: []byte("big 8388608\necho\n"), Stdout: &stdout})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitStatus != 0 {
		t.Fatalf("exit status = %d", res.ExitStatus)
	}
	want := append(pattern(size), '\n')
	if !bytes.Equal(stdout.Bytes(), want) {
		t.Fatalf("stdout: got %d bytes, want %d bytes of the pattern", stdout.Len(), len(want))
	}
}

func TestStderrIsCapped(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	s := openTest(t, srv, connector.Timeouts{})
	res, err := s.Run(context.Background(), connector.Request{Script: []byte("bigerr 200000\necho done\n")})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Stderr) != connector.MaxStderr || !res.StderrTruncated {
		t.Errorf("stderr: %d bytes, truncated %v; want %d bytes, truncated", len(res.Stderr), res.StderrTruncated, connector.MaxStderr)
	}
	if !bytes.Equal(res.Stderr, pattern(connector.MaxStderr)) {
		t.Error("stderr does not hold the first bytes written")
	}
}

type failingWriter struct{ n int }

var errConsumer = errors.New("consumer gave up")

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.n > 0 {
		return 0, errConsumer
	}
	w.n += len(p)
	return len(p), nil
}

// A consumer that stops reading ends the run at once, not at the timeout.
func TestStdoutWriterErrorAbortsRun(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	s := openTest(t, srv, connector.Timeouts{Command: 30 * time.Second})
	start := time.Now()
	_, err := s.Run(context.Background(), connector.Request{Script: []byte("big 100000000\n"), Stdout: &failingWriter{}})
	if !errors.Is(err, errConsumer) {
		t.Fatalf("Run error = %v, want the writer's error", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("Run took %s to give up", d)
	}
}

func TestConnectTimeout(t *testing.T) {
	port := silentListener(t)
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	tgt := connector.Target{Name: "silent", Host: "127.0.0.1", Port: port,
		Credential: "file:" + writeKeyFile(t, keys().clientPEM, 0o600),
		Timeouts:   connector.Timeouts{Connect: 300 * time.Millisecond}}
	start := time.Now()
	_, err := c.Open(context.Background(), tgt)
	var te *connector.TimeoutError
	if !errors.As(err, &te) || te.Phase != connector.PhaseConnect {
		t.Fatalf("Open error = %v, want a connect timeout", err)
	}
	if !errors.Is(err, connector.ErrUnreachable) || !errors.Is(err, connector.ErrTimeout) {
		t.Errorf("connect timeout should match ErrUnreachable and ErrTimeout: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Open took %s", d)
	}
}

func TestUnreachable(t *testing.T) {
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	tgt := connector.Target{Name: "closed", Host: "127.0.0.1", Port: closedPort(t),
		Credential: "file:" + writeKeyFile(t, keys().clientPEM, 0o600)}
	_, err := c.Open(context.Background(), tgt)
	var ue *connector.UnreachableError
	if !errors.As(err, &ue) {
		t.Fatalf("Open error = %v, want UnreachableError", err)
	}
	if errors.Is(err, connector.ErrTimeout) {
		t.Errorf("refused connection reported as a timeout: %v", err)
	}
}

func TestCommandTimeout(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	s := openTest(t, srv, connector.Timeouts{Command: 500 * time.Millisecond})
	var stdout bytes.Buffer
	start := time.Now()
	_, err := s.Run(context.Background(), connector.Request{Script: []byte("echo partial\nsleep\n"), Stdout: &stdout})
	var te *connector.TimeoutError
	if !errors.As(err, &te) || te.Phase != connector.PhaseCommand {
		t.Fatalf("Run error = %v, want a command timeout", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("Run took %s", d)
	}
	// What was streamed before the timeout is kept for a partial pass.
	if stdout.String() != "partial\n" {
		t.Errorf("stdout = %q, want %q", stdout.String(), "partial\n")
	}
	// The connection survives a command timeout.
	stdout.Reset()
	if _, err := s.Run(context.Background(), connector.Request{Script: []byte("echo again\n"), Stdout: &stdout}); err != nil {
		t.Fatalf("Run after a command timeout: %v", err)
	}
	if stdout.String() != "again\n" {
		t.Errorf("stdout = %q", stdout.String())
	}
}

func TestPassTimeout(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	s := openTest(t, srv, connector.Timeouts{Command: 30 * time.Second, Pass: time.Second})
	_, err := s.Run(context.Background(), connector.Request{Script: []byte("sleep\n")})
	var te *connector.TimeoutError
	if !errors.As(err, &te) || te.Phase != connector.PhasePass {
		t.Fatalf("Run error = %v, want a pass timeout", err)
	}
	// Once the pass is over, every later script is refused at once.
	start := time.Now()
	_, err = s.Run(context.Background(), connector.Request{Script: []byte("echo late\n")})
	if !errors.As(err, &te) || te.Phase != connector.PhasePass {
		t.Fatalf("Run after the pass = %v, want a pass timeout", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("late Run took %s", d)
	}
}

func TestCallerCancellation(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	s := openTest(t, srv, connector.Timeouts{})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)
	_, err := s.Run(ctx, connector.Request{Script: []byte("sleep\n")})
	if !errors.Is(err, context.Canceled) || errors.Is(err, connector.ErrTimeout) {
		t.Fatalf("Run error = %v, want context.Canceled", err)
	}
}

func TestOpenValidatesTarget(t *testing.T) {
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	_, err := c.Open(context.Background(), connector.Target{Name: "bad", Host: "a.example,*"})
	if err == nil || !strings.Contains(err.Error(), "contains") {
		t.Fatalf("Open error = %v, want a host validation error", err)
	}
	if _, statErr := os.Stat(c.knownHosts); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("known hosts file touched by an invalid target")
	}
}

func TestCloseTwice(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true})
	s := openTest(t, srv, connector.Timeouts{})
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

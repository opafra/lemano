// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Proxy commands run through a Unix shell, and the tests look for the
// proxy's process after it is closed.

//go:build unix

package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/opafra/lemano/internal/connector"
)

// The test binary doubles as a proxy command: run with proxyEnv set, the
// helper test below joins its standard input and output to a TCP
// connection, as "nc host port" would.
const (
	proxyEnv    = "LEMANO_TEST_PROXY"
	proxyPIDEnv = "LEMANO_TEST_PROXY_PID_FILE"
)

func TestHelperProxy(t *testing.T) {
	if os.Getenv(proxyEnv) != "1" {
		t.Skip("run as a proxy command only")
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if f := os.Getenv(proxyPIDEnv); f != "" {
		_ = os.WriteFile(f, []byte(strconv.Itoa(os.Getpid())), 0o600) //nolint:gosec // a path the test itself chose
	}
	conn, err := net.Dial("tcp", net.JoinHostPort(args[0], args[1])) //nolint:gosec // the test server the test itself started
	if err != nil {
		fmt.Fprintln(os.Stderr, "proxy:", err)
		os.Exit(3)
	}
	go func() { _, _ = io.Copy(conn, os.Stdin); _ = conn.(*net.TCPConn).CloseWrite() }()
	_, _ = io.Copy(os.Stdout, conn)
	os.Exit(0)
}

// proxyCommand is a proxy command that runs this test binary as a
// netcat. The environment it needs is set for the test.
func proxyCommand(t *testing.T) string {
	t.Helper()
	t.Setenv(proxyEnv, "1")
	return "'" + os.Args[0] + "' -test.run=^TestHelperProxy$ -- %h %p"
}

// keyFile writes the authorised client key and returns its path.
func keyFile(t *testing.T) string { return writeKeyFile(t, keys().clientPEM, 0o600) }

// behind returns a target for srv reached through the jump hosts, each of
// which logs in with the authorised key as an identity file.
func behind(t *testing.T, srv *testServer, jumps ...*testServer) connector.Target {
	t.Helper()
	tgt := srv.target("file:" + keyFile(t))
	for _, j := range jumps {
		tgt.Jumps = append(tgt.Jumps, connector.Hop{Name: "jump", Host: "127.0.0.1", Port: j.port(), User: "jumper",
			IdentityFiles: []string{keyFile(t)}})
	}
	return tgt
}

func knownHostsLines(t *testing.T, c *Connector) []string {
	t.Helper()
	b, err := os.ReadFile(c.knownHosts)
	if err != nil {
		t.Fatalf("read known hosts: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestJumpHost(t *testing.T) {
	target := startServer(t, serverOptions{})
	bastion := startServer(t, serverOptions{forward: true, hostKeys: []gossh.Signer{keys().hostB}})
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	tgt := behind(t, target, bastion)

	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var out strings.Builder
	if _, err := s.Run(t.Context(), connector.Request{Script: []byte("echo hello\n"), Stdout: &out}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if out.String() != "hello\n" {
		t.Errorf("output = %q", out.String())
	}
	// The target's own key is the session's; both are pinned, each under
	// its own address.
	if s.HostKey().Fingerprint != gossh.FingerprintSHA256(keys().hostA.PublicKey()) {
		t.Errorf("session host key = %s, want the target's", s.HostKey())
	}
	if f := bastion.forwards(); len(f) != 1 || f[0] != tgt.Address() {
		t.Errorf("bastion forwarded to %v, want [%s]", f, tgt.Address())
	}
	if u := bastion.users(); len(u) != 1 || u[0] != "jumper" {
		t.Errorf("bastion logins = %v, want [jumper]", u)
	}
	lines := knownHostsLines(t, c)
	want := []string{
		knownhosts.Line([]string{tgt.Jumps[0].Address()}, keys().hostB.PublicKey()),
		knownhosts.Line([]string{tgt.Address()}, keys().hostA.PublicKey()),
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("known hosts:\n%s\nwant:\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// TestJumpHostFromProxyJump reaches a jump host named in OpenSSH's syntax
// in the target itself, with no resolver: the jump host takes the
// target's own key, the only one the target file gives.
func TestJumpHostFromProxyJump(t *testing.T) {
	target := startServer(t, serverOptions{})
	bastion := startServer(t, serverOptions{forward: true, hostKeys: []gossh.Signer{keys().hostB}})
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	tgt := target.target("file:" + keyFile(t))
	tgt.ProxyJump = "jumper@127.0.0.1:" + strconv.Itoa(bastion.port())

	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Close()
	if u := bastion.users(); len(u) != 1 || u[0] != "jumper" {
		t.Errorf("bastion logins = %v", u)
	}
	if f := bastion.forwards(); len(f) != 1 || f[0] != tgt.Address() {
		t.Errorf("bastion forwards = %v", f)
	}

	// A jump host refusing every key names what it was offered.
	strict := startServer(t, serverOptions{forward: true, authorized: []gossh.PublicKey{keys().hostA.PublicKey()}})
	tgt.ProxyJump = "127.0.0.1:" + strconv.Itoa(strict.port())
	_, err = c.Open(t.Context(), tgt)
	var jump *connector.JumpHostError
	if !errors.As(err, &jump) || !errors.Is(err, connector.ErrAuth) || !strings.Contains(err.Error(), "(the target's)") {
		t.Errorf("Open error = %v, want an authentication failure at the jump host", err)
	}
}

func TestJumpHostChain(t *testing.T) {
	target := startServer(t, serverOptions{})
	first := startServer(t, serverOptions{forward: true, hostKeys: []gossh.Signer{keys().hostB}})
	second := startServer(t, serverOptions{forward: true, hostKeys: []gossh.Signer{keys().hostECDSA}})
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	tgt := behind(t, target, first, second)

	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Close()
	if f := first.forwards(); len(f) != 1 || f[0] != tgt.Jumps[1].Address() {
		t.Errorf("first hop forwarded to %v, want the second hop %s", f, tgt.Jumps[1].Address())
	}
	if f := second.forwards(); len(f) != 1 || f[0] != tgt.Address() {
		t.Errorf("second hop forwarded to %v, want the target %s", f, tgt.Address())
	}
	if n := len(knownHostsLines(t, c)); n != 3 {
		t.Errorf("%d keys pinned, want 3", n)
	}
}

func TestJumpHostUnknownKeyRefused(t *testing.T) {
	target := startServer(t, serverOptions{})
	bastion := startServer(t, serverOptions{forward: true, hostKeys: []gossh.Signer{keys().hostB}})
	c := newTestConnector(t, Config{})
	tgt := behind(t, target, bastion)

	_, err := c.Open(t.Context(), tgt)
	var jump *connector.JumpHostError
	var unknown *connector.UnknownHostKeyError
	if !errors.As(err, &jump) || !errors.As(err, &unknown) {
		t.Fatalf("Open error = %v, want an unknown host key at the jump host", err)
	}
	if jump.Address != tgt.Jumps[0].Address() || unknown.Address != tgt.Jumps[0].Address() {
		t.Errorf("error names %s / %s, want the jump host %s", jump.Address, unknown.Address, tgt.Jumps[0].Address())
	}
	if !strings.Contains(err.Error(), "jump host "+tgt.Jumps[0].Address()) {
		t.Errorf("message %q does not name the jump host", err)
	}
	if len(bastion.forwards()) != 0 {
		t.Error("the target was reached through a jump host whose key is not pinned")
	}
	if _, err := os.Stat(c.knownHosts); err == nil {
		t.Errorf("something was pinned: %v", knownHostsLines(t, c))
	}
}

func TestJumpHostChangedKeyRefused(t *testing.T) {
	target := startServer(t, serverOptions{})
	bastion := startServer(t, serverOptions{forward: true, hostKeys: []gossh.Signer{keys().hostB}})
	tgt := behind(t, target, bastion)
	dir := t.TempDir()
	known := filepath.Join(dir, "known_hosts")
	// Pin another key for the bastion.
	if err := os.WriteFile(known, []byte(knownhosts.Line([]string{tgt.Jumps[0].Address()}, keys().hostA.PublicKey())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := newTestConnector(t, Config{KnownHostsPath: known, AcceptNewHostKey: true})

	_, err := c.Open(t.Context(), tgt)
	var jump *connector.JumpHostError
	var changed *connector.ChangedHostKeyError
	if !errors.As(err, &jump) || !errors.As(err, &changed) {
		t.Fatalf("Open error = %v, want a changed host key at the jump host", err)
	}
	if changed.Presented.Fingerprint != gossh.FingerprintSHA256(keys().hostB.PublicKey()) {
		t.Errorf("presented = %s", changed.Presented)
	}
	if len(bastion.forwards()) != 0 {
		t.Error("the connection went on through a jump host with a changed key")
	}

	// Re-pinning the bastion as a target of its own, given its exact
	// fingerprint, lets the connection through.
	hop := connector.Target{Name: "test", Host: "127.0.0.1", Port: bastion.port(), User: "jumper",
		IdentityFiles: tgt.Jumps[0].IdentityFiles}
	if _, err := c.Rekey(t.Context(), hop, gossh.FingerprintSHA256(keys().hostB.PublicKey())); err != nil {
		t.Fatalf("Rekey: %v", err)
	}
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open after rekey: %v", err)
	}
	_ = s.Close()
}

func TestRekeyThroughJumpHost(t *testing.T) {
	target := startServer(t, serverOptions{hostKeys: []gossh.Signer{keys().hostA}})
	bastion := startServer(t, serverOptions{forward: true, hostKeys: []gossh.Signer{keys().hostB}})
	tgt := behind(t, target, bastion)
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	rk := newTestConnector(t, Config{KnownHostsPath: c.knownHosts})
	// The fingerprint must be the target's: the bastion's is refused.
	_, err = rk.Rekey(t.Context(), tgt, gossh.FingerprintSHA256(keys().hostB.PublicKey()))
	if !errors.Is(err, ErrFingerprintMismatch) {
		t.Fatalf("Rekey with the bastion's fingerprint: %v, want a mismatch", err)
	}
	if _, err := rk.Rekey(t.Context(), tgt, gossh.FingerprintSHA256(keys().hostA.PublicKey())); err != nil {
		t.Fatalf("Rekey: %v", err)
	}
	if n := len(bastion.forwards()); n < 2 {
		t.Errorf("the rekey did not go through the bastion (%d forwards)", n)
	}
}

func TestProxyCommand(t *testing.T) {
	srv := startServer(t, serverOptions{})
	tgt := srv.target("file:" + keyFile(t))
	tgt.ProxyCommand = proxyCommand(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	t.Setenv(proxyPIDEnv, pidFile)
	c := newTestConnector(t, Config{AcceptNewHostKey: true})

	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var out strings.Builder
	if _, err := s.Run(t.Context(), connector.Request{Script: []byte("echo through\n"), Stdout: &out}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if out.String() != "through\n" {
		t.Errorf("output = %q", out.String())
	}
	if lines := knownHostsLines(t, c); len(lines) != 1 || !strings.HasPrefix(lines[0], "[127.0.0.1]:"+strconv.Itoa(srv.port())+" ") {
		t.Errorf("known hosts = %v; want the key pinned under the target's address", lines)
	}
	b, err := os.ReadFile(pidFile) //nolint:gosec // a file in the test's own folder
	if err != nil {
		t.Fatalf("the proxy command did not run: %v", err)
	}
	pid, _ := strconv.Atoi(string(b))
	if err := s.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	// Closing the session kills the command and reaps it.
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("proxy command %d still exists after Close: %v", pid, err)
	}
}

// TestProxyCommandKilled checks that closing the session kills a proxy
// command that would outlive its connection, with its children.
func TestProxyCommandKilled(t *testing.T) {
	srv := startServer(t, serverOptions{})
	proxyCommand(t) // sets the helper's environment
	pidFile := filepath.Join(t.TempDir(), "pid")
	tgt := srv.target("file:" + keyFile(t))
	tgt.ProxyCommand = `sh -c "echo \$\$ >'` + pidFile + `'; '` + os.Args[0] + `' -test.run=^TestHelperProxy$ -- %h %p; sleep 300"`
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Errorf("Close: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return: the proxy command was left running")
	}
	b, err := os.ReadFile(pidFile) //nolint:gosec // a file in the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("proxy shell %d still exists after Close: %v", pid, err)
	}
}

func TestProxyCommandForFirstJumpHost(t *testing.T) {
	target := startServer(t, serverOptions{})
	bastion := startServer(t, serverOptions{forward: true, hostKeys: []gossh.Signer{keys().hostB}})
	tgt := behind(t, target, bastion)
	tgt.Jumps[0].ProxyCommand = proxyCommand(t)
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Close()
	if len(bastion.forwards()) != 1 {
		t.Errorf("bastion forwards = %v", bastion.forwards())
	}
}

func TestProxyCommandFailure(t *testing.T) {
	srv := startServer(t, serverOptions{})
	const marker = "SECRET-TOKEN-0f7d"
	tests := []struct {
		name       string
		command    string
		wantStatus []int
		wantStderr string
		wantInErr  string
	}{
		{"exits", "sh -c 'printf \"boom\\033[31m\\n\" >&2; exit 3' " + marker, []int{3}, `boom\x1b[31m`, "exited with status 3"},
		{"exits at once without output", "true " + marker, []int{0}, "", "exited with status 0"},
		// The output closes well before the exit: the command's own
		// status is still the one reported, never our kill.
		{"closes its output, then exits", "sh -c 'exec >&-; sleep 0.3; exit 4' " + marker, []int{4}, "", "exited with status 4"},
		// The wording and the status depend on the user's shell: most
		// give 127, bash 3.2 gives 126 when exec finds no file. Every
		// shell names the program.
		{"not found", "/nonexistent/proxy " + marker, []int{126, 127}, "/nonexistent/proxy", "exited with status"},
		{"unknown token", "nc %x " + marker, []int{-1}, "", "%x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tgt := srv.target("file:" + keyFile(t))
			tgt.ProxyCommand = tt.command
			tgt.Timeouts = connector.Timeouts{Connect: 5 * time.Second}
			c := newTestConnector(t, Config{AcceptNewHostKey: true})
			_, err := c.Open(t.Context(), tgt)
			var pe *connector.ProxyCommandError
			if !errors.As(err, &pe) || !errors.Is(err, connector.ErrUnreachable) {
				t.Fatalf("Open error = %v, want a proxy command error", err)
			}
			if !slices.Contains(tt.wantStatus, pe.ExitStatus) {
				t.Errorf("exit status = %d, want one of %v", pe.ExitStatus, tt.wantStatus)
			}
			if tt.wantStderr != "" && !strings.Contains(pe.Stderr, tt.wantStderr) {
				t.Errorf("stderr = %q, want it to hold %q", pe.Stderr, tt.wantStderr)
			}
			msg := err.Error()
			if !strings.Contains(msg, tt.wantInErr) {
				t.Errorf("message %q lacks %q", msg, tt.wantInErr)
			}
			if strings.Contains(msg, marker) || strings.Contains(msg, "\033") {
				t.Errorf("message %q shows the command or raw control characters", msg)
			}
		})
	}
}

// A handshake that fails for another reason than a lost connection is
// reported as that failure, at once, though the proxy command still runs.
func TestProxyCommandAuthFailure(t *testing.T) {
	srv := startServer(t, serverOptions{})
	proxyCommand(t) // sets the helper's environment
	tgt := srv.target("file:" + writeKeyFile(t, keys().strangerPEM, 0o600))
	tgt.ProxyCommand = `sh -c "'` + os.Args[0] + `' -test.run=^TestHelperProxy$ -- %h %p; sleep 300"`
	tgt.Timeouts = connector.Timeouts{Connect: 10 * time.Second}
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	start := time.Now()
	_, err := c.Open(t.Context(), tgt)
	var pe *connector.ProxyCommandError
	if errors.As(err, &pe) || !errors.Is(err, connector.ErrAuth) {
		t.Fatalf("Open error = %v, want an authentication failure", err)
	}
	if d := time.Since(start); d >= proxyExitGrace {
		t.Errorf("Open took %v, want less than the %v grace", d, proxyExitGrace)
	}
}

// A command that Close ended has no status of its own to report.
func TestProxyCommandStoppedByClose(t *testing.T) {
	ep := endpoint{hop: connector.Hop{Host: "127.0.0.1", Port: 22, User: "ops", ProxyCommand: "sleep 30"}, original: "h"}
	p, err := startProxy(t.Context(), ep)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.exitError(time.Second); err != nil {
		t.Errorf("exitError after Close = %v, want nil", err)
	}
}

func TestProxyCommandTokens(t *testing.T) {
	ep := endpoint{hop: connector.Hop{Host: "Web.Example.com", Port: 2222, User: "ops"}, original: "web"}
	got, err := expandProxyCommand("ssh -W %h:%p -l %r gw # %n %%", ep)
	if err != nil {
		t.Fatal(err)
	}
	if want := "ssh -W web.example.com:2222 -l ops gw # web %"; got != want {
		t.Errorf("expanded = %q, want %q", got, want)
	}
	ep.hop.User = "a;rm -rf /"
	if _, err := expandProxyCommand("x %r", ep); err == nil {
		t.Error("a user with shell characters was put into a proxy command")
	}
	if _, err := expandProxyCommand("x %", ep); err == nil {
		t.Error("a lone % was accepted")
	}
}

func TestIdentityFiles(t *testing.T) {
	srv := startServer(t, serverOptions{})
	stranger := writeKeyFile(t, keys().strangerPEM, 0o600)
	good := keyFile(t)
	protected := writeKeyFile(t, keys().clientProtPEM, 0o600)
	pubOnly := writeKeyFile(t, gossh.MarshalAuthorizedKey(keys().client.PublicKey()), 0o644)
	missing := filepath.Join(t.TempDir(), "absent")
	tooOpen := writeKeyFile(t, keys().clientPEM, 0o644)

	tests := []struct {
		name      string
		cred      string
		files     []string
		only      bool
		agent     []any // keys the agent holds; nil means no agent
		agentSock string
		wantErr   error
		wantInErr []string
	}{
		{name: "files in order, the first refused", files: []string{missing, stranger, good}},
		{name: "after the credential", cred: "file:" + stranger, files: []string{good}},
		{name: "protected file without agent", files: []string{protected}, wantErr: connector.ErrCredential,
			wantInErr: []string{protected, "passphrase-protected"}},
		{name: "protected file refused names it", files: []string{stranger, protected}, wantErr: connector.ErrAuth,
			wantInErr: []string{protected + " (passphrase-protected and not in the SSH agent)"}},
		{name: "protected file through the agent", files: []string{protected}, agent: []any{keys().clientPriv}},
		{name: "public key selects the agent's key", files: []string{pubOnly}, agent: []any{keys().clientPriv}, only: true},
		{name: "identities only leaves the agent's other keys out", files: []string{stranger}, only: true,
			agent: []any{keys().clientPriv}, wantErr: connector.ErrAuth},
		{name: "agent keys besides the files", files: []string{stranger}, agent: []any{keys().clientPriv}},
		{name: "too open file skipped", files: []string{tooOpen}, wantErr: connector.ErrCredential, wantInErr: []string{"too open"}},
		{name: "agent turned off", files: []string{stranger}, agent: []any{keys().clientPriv}, agentSock: connector.NoProxy,
			wantErr: connector.ErrAuth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := map[string]string{}
			if tt.agent != nil {
				env["SSH_AUTH_SOCK"] = startAgent(t, tt.agent...)
			}
			c := newTestConnector(t, Config{AcceptNewHostKey: true, LookupEnv: mapEnv(env)})
			tgt := srv.target(tt.cred)
			tgt.IdentityFiles, tgt.IdentitiesOnly, tgt.IdentityAgent = tt.files, tt.only, tt.agentSock
			s, err := c.Open(t.Context(), tgt)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("Open: %v", err)
				}
				_ = s.Close()
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Open error = %v, want %v", err, tt.wantErr)
			}
			for _, w := range tt.wantInErr {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("message %q lacks %q", err, w)
				}
			}
			if strings.Contains(err.Error(), "PRIVATE KEY") {
				t.Errorf("message %q holds key material", err)
			}
		})
	}
}

func TestRouteValidation(t *testing.T) {
	srv := startServer(t, serverOptions{})
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	for name, tgt := range map[string]connector.Target{
		"jump and command": func() connector.Target {
			t := srv.target("")
			t.ProxyJump, t.ProxyCommand = "gw", "nc %h %p"
			return t
		}(),
		"command on a later hop": func() connector.Target {
			t := srv.target("")
			t.Jumps = []connector.Hop{{Host: "a"}, {Host: "b", ProxyCommand: "nc %h %p"}}
			return t
		}(),
		"bad jump list": func() connector.Target {
			t := srv.target("")
			t.ProxyJump = "-oProxyCommand=x"
			return t
		}(),
	} {
		if _, err := c.Open(context.Background(), tgt); err == nil {
			t.Errorf("%s: Open accepted the target", name)
		}
	}
}

// TestEndpointConnectTimeout checks that a jump host's ConnectTimeout can
// shorten the target's connect timeout but never lengthen it.
func TestEndpointConnectTimeout(t *testing.T) {
	tgt := connector.Target{Name: "t", Host: "h", Jumps: []connector.Hop{
		{Host: "longer", ConnectTimeout: time.Hour},
		{Host: "shorter", ConnectTimeout: 2 * time.Second},
		{Host: "unset"},
	}}
	eps, err := endpoints(tgt, connector.Credential{Kind: connector.CredentialAgent}, connector.Timeouts{Connect: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	want := []time.Duration{10 * time.Second, 2 * time.Second, 10 * time.Second, 10 * time.Second}
	for i, ep := range eps {
		if ep.connect != want[i] {
			t.Errorf("endpoint %d (%s): connect timeout %s, want %s", i, ep.hop.Host, ep.connect, want[i])
		}
	}
}

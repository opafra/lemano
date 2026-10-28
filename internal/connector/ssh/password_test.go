// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

const (
	loginPassword = "login-pw-7f3a" //nolint:gosec // G101: a made-up password for the test server
	sudoPW        = "sudo-pw-91c2"  //nolint:gosec // G101: as above
	pwEnv         = "LEMANO_TEST_PASSWORD"
	sudoEnv       = "LEMANO_TEST_SUDO_PASSWORD"
)

// passwordConnector is a connector that finds the passwords in env.
func passwordConnector(t *testing.T, acceptNew bool, env map[string]string, prompt connector.Prompter) *Connector {
	t.Helper()
	return newTestConnector(t, Config{AcceptNewHostKey: acceptNew, LookupEnv: mapEnv(env),
		Passwords: connector.NewPasswords(prompt, mapEnv(env))})
}

// noSecrets fails the test if msg holds a password.
func noSecrets(t *testing.T, msg string) {
	t.Helper()
	for _, s := range []string{loginPassword, sudoPW, "wrong-pw"} {
		if strings.Contains(msg, s) {
			t.Errorf("%q holds a password", msg)
		}
	}
}

func TestPasswordLogin(t *testing.T) {
	for _, tc := range []struct {
		name    string
		opts    serverOptions
		given   string
		wantErr error
	}{
		{"password", serverOptions{password: loginPassword}, loginPassword, nil},
		{"keyboard-interactive only", serverOptions{password: loginPassword, kbdOnly: true}, loginPassword, nil},
		{"wrong password", serverOptions{password: loginPassword}, "wrong-pw", connector.ErrAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.authorized = []gossh.PublicKey{}
			srv := startServer(t, tc.opts)
			c := passwordConnector(t, true, map[string]string{pwEnv: tc.given}, nil)
			tgt := srv.target("")
			tgt.Password = "env:" + pwEnv
			s, err := c.Open(t.Context(), tgt)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Open error = %v, want %v", err, tc.wantErr)
				}
				if !strings.Contains(err.Error(), "the password (env)") {
					t.Errorf("message %q does not say the password was offered", err)
				}
				noSecrets(t, err.Error())
				return
			}
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer func() { _ = s.Close() }()
			if login, _ := s.(connector.AuthReporter).PasswordsUsed(); !login {
				t.Error("the session does not report the password login")
			}
		})
	}
}

// TestPasswordNeverSentBeforePinning checks that a host whose key is not
// pinned never receives the password.
func TestPasswordNeverSentBeforePinning(t *testing.T) {
	srv := startServer(t, serverOptions{password: loginPassword, authorized: []gossh.PublicKey{}})
	asked := 0
	c := passwordConnector(t, false, nil, func(context.Context, string) ([]byte, error) {
		asked++
		return []byte(loginPassword), nil
	})
	for _, ref := range []string{"env:" + pwEnv, "prompt"} {
		tgt := srv.target("")
		tgt.Password = ref
		_, err := c.Open(t.Context(), tgt)
		if !errors.Is(err, connector.ErrHostKeyUnknown) {
			t.Fatalf("%s: Open error = %v, want an unknown host key", ref, err)
		}
	}
	srv.mu.Lock()
	n := srv.passwords
	srv.mu.Unlock()
	if n != 0 {
		t.Errorf("the server received %d password attempts from a host whose key is not pinned", n)
	}
	if asked != 1 {
		t.Errorf("the prompt was shown %d times, want once (it is asked before connecting)", asked)
	}
}

// TestKeysBeforePassword checks that a key that works is used and the
// password is not even asked for.
func TestKeysBeforePassword(t *testing.T) {
	srv := startServer(t, serverOptions{password: loginPassword})
	c := passwordConnector(t, true, map[string]string{pwEnv: loginPassword}, nil)
	tgt := srv.target("file:" + keyFile(t))
	tgt.Password = "env:" + pwEnv
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	if login, _ := s.(connector.AuthReporter).PasswordsUsed(); login {
		t.Error("the password was used although the key works")
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.passwords != 0 {
		t.Errorf("%d password attempts", srv.passwords)
	}
}

// batchPasswords registers a fake source that gives a target's passwords in
// one go, and counts how often it is asked.
func batchPasswords(t *testing.T, answer func(connector.PasswordRequest) connector.PasswordResult) (*connector.Passwords, *[][]connector.PasswordRequest) {
	t.Helper()
	p := connector.NewPasswords(nil, nil)
	var calls [][]connector.PasswordRequest
	p.RegisterBatch(connector.SecretExternal, func(_ context.Context, reqs []connector.PasswordRequest) []connector.PasswordResult {
		calls = append(calls, reqs)
		out := make([]connector.PasswordResult, len(reqs))
		for i, r := range reqs {
			out[i] = answer(r)
		}
		return out
	})
	return p, &calls
}

// TestPrefetchedPasswordsComeFromOneBatchBeforeTheConnection checks that a
// target's login and sudo passwords from one source are fetched together,
// once, before the connection, and that each is wiped when it is done with:
// the login one when the connection is made, the sudo one with the session.
func TestPrefetchedPasswordsComeFromOneBatchBeforeTheConnection(t *testing.T) {
	srv := startServer(t, serverOptions{password: loginPassword, authorized: []gossh.PublicKey{}})
	var secrets []*connector.Secret
	p, calls := batchPasswords(t, func(r connector.PasswordRequest) connector.PasswordResult {
		pw := loginPassword
		if r.Purpose == connector.PurposeSudo {
			pw = sudoPW
		}
		s := connector.NewSecret([]byte(pw))
		secrets = append(secrets, s)
		return connector.PasswordResult{Secret: s}
	})
	c := newTestConnector(t, Config{AcceptNewHostKey: true, Passwords: p})
	tgt := srv.target("")
	tgt.Password, tgt.SudoPassword = "ansible://web?inventory=hosts", "ansible://web?inventory=hosts"
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if len(*calls) != 1 || len((*calls)[0]) != 2 {
		t.Fatalf("the source was asked %d times: %+v", len(*calls), *calls)
	}
	if len(secrets) != 2 || secrets[0].Bytes() != nil {
		t.Errorf("the login password is still in memory after the connection was made")
	}
	if secrets[1].Bytes() == nil {
		t.Error("the sudo password was wiped before the session closed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if secrets[1].Bytes() != nil {
		t.Error("the sudo password is still in memory after the session closed")
	}
}

// TestPrefetchFailureMattersOnlyWhenThePasswordIsNeeded checks that a
// password that could not be fetched ahead of the connection fails it only
// if the server asks for the password: a key that works is enough.
func TestPrefetchFailureMattersOnlyWhenThePasswordIsNeeded(t *testing.T) {
	failing := func(r connector.PasswordRequest) connector.PasswordResult {
		return connector.PasswordResult{Err: errors.New(string(r.Purpose) + " password of host web from Ansible: the sets-none reason")}
	}
	srv := startServer(t, serverOptions{password: loginPassword})
	p, calls := batchPasswords(t, failing)
	c := newTestConnector(t, Config{AcceptNewHostKey: true, Passwords: p})

	tgt := srv.target("file:" + keyFile(t))
	tgt.Password, tgt.SudoPassword = "ansible://web", "ansible://web"
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("a working key and a password that could not be fetched: Open = %v", err)
	}
	_ = s.Close()
	if len(*calls) != 1 {
		t.Errorf("the source was asked %d times", len(*calls))
	}

	pwOnly := startServer(t, serverOptions{password: loginPassword, authorized: []gossh.PublicKey{}})
	tgt = pwOnly.target("")
	tgt.Password = "ansible://web"
	_, err = c.Open(t.Context(), tgt)
	var ce *connector.CredentialError
	if !errors.Is(err, connector.ErrCredential) || !errors.As(err, &ce) || !strings.Contains(err.Error(), "sets-none reason") {
		t.Errorf("Open error = %v, want a credential error with the reason", err)
	}
}

func TestPasswordPromptWithoutTerminal(t *testing.T) {
	srv := startServer(t, serverOptions{password: loginPassword})
	c := passwordConnector(t, true, nil, nil)
	tgt := srv.target("")
	tgt.Password = "prompt"
	if _, err := c.Open(t.Context(), tgt); err == nil || !strings.Contains(err.Error(), "no terminal") {
		t.Errorf("Open error = %v, want one saying there is no terminal", err)
	}
}

func TestSudoPassword(t *testing.T) {
	srv := startServer(t, serverOptions{sudoPassword: sudoPW})
	c := passwordConnector(t, true, map[string]string{sudoEnv: sudoPW}, nil)
	tgt := srv.target("file:" + keyFile(t))
	tgt.SudoPassword = "env:" + sudoEnv
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	for i := range 2 {
		var out bytes.Buffer
		res, err := s.Run(t.Context(), connector.Request{Script: []byte("whoami\nerr to-stderr\n"), Stdout: &out, Sudo: connector.SudoRequired})
		if err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
		if out.String() != "root\n" || res.Privilege != connector.PrivilegeRoot || string(res.Stderr) != "to-stderr\n" {
			t.Errorf("run %d: stdout %q, stderr %q, privilege %s", i, out.String(), res.Stderr, res.Privilege)
		}
	}
	if _, sudo := s.(connector.AuthReporter).PasswordsUsed(); !sudo {
		t.Error("the session does not report the sudo password")
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.sudoTries) != 2 {
		t.Errorf("sudo read %d passwords, want one per run", len(srv.sudoTries))
	}
	for _, cmd := range srv.commands {
		noSecrets(t, cmd)
	}
}

func TestSudoPasswordRefused(t *testing.T) {
	srv := startServer(t, serverOptions{sudoPassword: sudoPW})
	c := passwordConnector(t, true, map[string]string{sudoEnv: "wrong-pw"}, nil)
	tgt := srv.target("file:" + keyFile(t))
	tgt.SudoPassword = "env:" + sudoEnv
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	for i := range 2 {
		_, err := s.Run(t.Context(), connector.Request{Script: []byte("whoami\n"), Sudo: connector.SudoIfPermitted})
		if !errors.Is(err, connector.ErrSudoPassword) || !strings.Contains(err.Error(), "refused") {
			t.Fatalf("run %d: error = %v, want the sudo password refused", i, err)
		}
		noSecrets(t, err.Error())
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	// One attempt, then nothing more: no retry, not even on the next run.
	if len(srv.sudoTries) != 1 {
		t.Errorf("sudo read %d passwords, want exactly one", len(srv.sudoTries))
	}
}

// TestSudoWithoutPasswordFirst checks that sudo -n is used when it works:
// the sudo password is then never sent.
func TestSudoWithoutPasswordFirst(t *testing.T) {
	srv := startServer(t, serverOptions{sudoAllowed: true, sudoPassword: sudoPW})
	c := passwordConnector(t, true, map[string]string{sudoEnv: sudoPW}, nil)
	tgt := srv.target("file:" + keyFile(t))
	tgt.SudoPassword = "env:" + sudoEnv
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	var out bytes.Buffer
	if _, err := s.Run(t.Context(), connector.Request{Script: []byte("whoami\n"), Stdout: &out, Sudo: connector.SudoRequired}); err != nil || out.String() != "root\n" {
		t.Fatalf("Run: %q, %v", out.String(), err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.sudoTries) != 0 {
		t.Errorf("the sudo password was sent although sudo -n works")
	}
}

func TestSudoWatcher(t *testing.T) {
	var tail bytes.Buffer
	w := &sudoWatcher{prompt: []byte("lemano-sudo-x:"), marker: []byte("lemano-sudo-ok-x"), after: &tail}
	var got []sudoEvent
	for _, chunk := range []string{"lecture\n[sudo: lemano-su", "do-x:] Password: ", "\nlemano-sudo-ok", "-x\nscript err", "or\n"} {
		got = append(got, w.feed([]byte(chunk))...)
	}
	if len(got) != 2 || got[0] != eventPrompt || got[1] != eventMarker {
		t.Errorf("events = %v, want a prompt then the marker", got)
	}
	if tail.String() != "script error\n" {
		t.Errorf("script stderr = %q", tail.String())
	}

	w = &sudoWatcher{prompt: []byte("P:"), marker: []byte("M"), after: &tail}
	got = w.feed([]byte("P:Sorry, try again.\nP:"))
	if len(got) != 2 {
		t.Errorf("events = %v, want two prompts", got)
	}
	if c := w.chatter(); !strings.Contains(c, "Sorry") || strings.Contains(c, "P:") {
		t.Errorf("chatter = %q", c)
	}
}

// TestKeyboardInteractiveEchoedQuestion checks that a question whose
// answer would be shown is refused: the password is never its answer, even
// when it comes with a password question.
func TestKeyboardInteractiveEchoedQuestion(t *testing.T) {
	for name, q := range map[string]struct {
		questions []string
		echos     []bool
	}{
		"echoed":           {[]string{"Code: "}, []bool{true}},
		"password, echoed": {[]string{"Password: ", "Username: "}, []bool{false, true}},
		"echoed, password": {[]string{"Username: ", "Password: "}, []bool{true, false}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := startServer(t, serverOptions{password: loginPassword, kbdOnly: true, authorized: []gossh.PublicKey{},
				kbdQuestions: q.questions, kbdEchos: q.echos})
			c := passwordConnector(t, true, map[string]string{pwEnv: loginPassword}, nil)
			tgt := srv.target("")
			tgt.Password = "env:" + pwEnv
			s, err := c.Open(t.Context(), tgt)
			if s != nil {
				_ = s.Close()
			}
			if !errors.Is(err, connector.ErrAuth) {
				t.Errorf("Open error = %v, want an authentication failure", err)
			}
			srv.mu.Lock()
			defer srv.mu.Unlock()
			for _, a := range srv.kbdAnswers {
				if a == loginPassword {
					t.Error("the password was given as the answer to a question whose answer is echoed")
				}
			}
		})
	}
}

// openSudo opens a session to srv whose target has the sudo password, with
// a short command timeout.
func openSudo(t *testing.T, srv *testServer) connector.Session {
	t.Helper()
	c := passwordConnector(t, true, map[string]string{sudoEnv: sudoPW}, nil)
	tgt := srv.target("file:" + keyFile(t))
	tgt.SudoPassword = "env:" + sudoEnv
	tgt.Timeouts = connector.Timeouts{Command: 2 * time.Second}
	s, err := c.Open(t.Context(), tgt)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// TestSudoPromptUnique checks that each connection has its own sudo
// prompt, long and random enough that the host cannot know it in advance,
// and that a prompt other than this connection's own, a fixed one or an
// earlier connection's, never gets the password.
func TestSudoPromptUnique(t *testing.T) {
	srv := startServer(t, serverOptions{sudoPassword: sudoPW})
	first := openSudo(t, srv).(*session).sudoPassword.prompt
	second := openSudo(t, srv).(*session).sudoPassword.prompt
	if first == second {
		t.Fatalf("two connections share the sudo prompt %q", first)
	}
	for _, p := range []string{first, second} {
		random := strings.TrimSuffix(strings.TrimPrefix(p, "lemano-sudo-"), ":")
		if len(random) < 24 || strings.Trim(random, "0123456789abcdef") != "" {
			t.Errorf("prompt %q: want at least 24 random hex digits", p)
		}
	}

	for _, foreign := range []string{"lemano-sudo:", "Password:", first} {
		t.Run(foreign, func(t *testing.T) {
			srv := startServer(t, serverOptions{sudoPassword: sudoPW, sudoPrompt: foreign})
			s := openSudo(t, srv)
			if _, err := s.Run(t.Context(), connector.Request{Script: []byte("whoami\n"), Sudo: connector.SudoRequired}); err == nil {
				t.Error("the script ran although sudo never printed this connection's prompt")
			}
			srv.mu.Lock()
			defer srv.mu.Unlock()
			if len(srv.sudoTries) > 0 && srv.sudoTries[0] != "" {
				t.Errorf("the password was sent after a prompt that was not this connection's")
			}
		})
	}
}

// TestSudoPasswordNotKept checks the case where sudo takes the password
// but keeps no authentication for sudo -n: the script does not run and
// the error says why.
func TestSudoPasswordNotKept(t *testing.T) {
	srv := startServer(t, serverOptions{sudoPassword: sudoPW, sudoNoCache: true})
	s := openSudo(t, srv)
	_, err := s.Run(t.Context(), connector.Request{Script: []byte("whoami\n"), Sudo: connector.SudoRequired})
	if !errors.Is(err, connector.ErrSudoPassword) || !strings.Contains(err.Error(), "timestamp_timeout") {
		t.Errorf("Run error = %v, want sudo -n refused after the password", err)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// testKeys are generated once per test run: key generation is the slow
// part of setting up a server, and no test depends on fresh keys.
type testKeys struct {
	hostA, hostB  gossh.Signer // two ed25519 host keys, for the changed key case
	hostECDSA     gossh.Signer // a host key of another type
	clientPriv    ed25519.PrivateKey
	client        gossh.Signer // the authorised client key
	clientPEM     []byte
	clientProtPEM []byte // the authorised key, passphrase-protected
	strangerPEM   []byte // a client key the server does not know
}

var keys = sync.OnceValue(func() testKeys {
	var k testKeys
	k.hostA = mustSigner(newEd25519())
	k.hostB = mustSigner(newEd25519())
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	k.hostECDSA = mustSigner(ec)
	k.clientPriv = newEd25519()
	k.client = mustSigner(k.clientPriv)
	k.clientPEM = marshalKey(k.clientPriv, "")
	k.clientProtPEM = marshalKey(k.clientPriv, "correct horse battery staple")
	k.strangerPEM = marshalKey(newEd25519(), "")
	return k
})

func newEd25519() ed25519.PrivateKey {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return priv
}

func mustSigner(key any) gossh.Signer {
	s, err := gossh.NewSignerFromKey(key)
	if err != nil {
		panic(err)
	}
	return s
}

func marshalKey(key ed25519.PrivateKey, passphrase string) []byte {
	var block *pem.Block
	var err error
	if passphrase == "" {
		block, err = gossh.MarshalPrivateKey(key, "")
	} else {
		block, err = gossh.MarshalPrivateKeyWithPassphrase(key, "", []byte(passphrase))
	}
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(block)
}

// serverOptions sets how the test server behaves.
type serverOptions struct {
	hostKeys    []gossh.Signer // default: keys().hostA
	authorized  []gossh.PublicKey
	loginRoot   bool // the login account is root
	sudoAllowed bool // sudo -n works for the login account
	forward     bool // accept direct-tcpip channels, as a jump host does
	// password, when set, is accepted as the login password, by the
	// password method and by keyboard-interactive; kbdOnly offers only
	// keyboard-interactive.
	password string
	kbdOnly  bool
	// kbdQuestions and kbdEchos, when set, are the keyboard-interactive
	// questions asked instead of one "Password: " that is not echoed.
	kbdQuestions []string
	kbdEchos     []bool
	// sudoPassword, when set, is what the fake sudo -S asks for.
	sudoPassword string
	// sudoNoCache makes sudo -n refuse after sudo -v took the password, as
	// with timestamp_timeout=0.
	sudoNoCache bool
	// sudoPrompt, when set, is printed by the fake sudo instead of the
	// prompt the command gives it, as a host that tries to make Lemano
	// answer another prompt would.
	sudoPrompt string
}

// testServer is an SSH server on 127.0.0.1 that interprets a tiny script
// language instead of running a shell. It answers exactly the commands
// the connector sends ("sh -s" and "sudo -n sh -s") and the two probe
// scripts; anything else exits 127.
//
// Script lines, read from standard input:
//
//	echo <text>     prints text and a newline
//	err <text>      prints text and a newline on standard error
//	big <n>         prints n bytes of a known pattern
//	bigerr <n>      prints n bytes of the pattern on standard error
//	whoami          prints "root" or "user", the privilege the script got
//	sleep [<dur>]   waits for dur, or until the client closes the channel
//	exit <n>        stops with exit status n
type testServer struct {
	t    *testing.T
	opts serverOptions
	ln   net.Listener
	cfg  *gossh.ServerConfig
	wg   sync.WaitGroup

	mu         sync.Mutex
	commands   []string // exec commands received, in order
	forwarded  []string // addresses forwarded to, in order
	logins     []string // users that authenticated, in order
	passwords  int      // password and keyboard-interactive attempts
	kbdAnswers []string // every keyboard-interactive answer received
	sudoTries  []string // the lines the fake sudo read as passwords
}

func startServer(t *testing.T, opts serverOptions) *testServer {
	t.Helper()
	if len(opts.hostKeys) == 0 {
		opts.hostKeys = []gossh.Signer{keys().hostA}
	}
	if opts.authorized == nil {
		opts.authorized = []gossh.PublicKey{keys().client.PublicKey()}
	}
	s := &testServer{t: t, opts: opts}
	s.cfg = &gossh.ServerConfig{
		PublicKeyCallback: func(_ gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
			for _, k := range opts.authorized {
				if bytes.Equal(k.Marshal(), key.Marshal()) {
					return &gossh.Permissions{}, nil
				}
			}
			return nil, errors.New("unknown key")
		},
	}
	if opts.password != "" {
		check := func(got []byte) error {
			s.mu.Lock()
			s.passwords++
			s.mu.Unlock()
			if string(got) != opts.password {
				return errors.New("wrong password")
			}
			return nil
		}
		if !opts.kbdOnly {
			s.cfg.PasswordCallback = func(_ gossh.ConnMetadata, pw []byte) (*gossh.Permissions, error) {
				return &gossh.Permissions{}, check(pw)
			}
		}
		s.cfg.KeyboardInteractiveCallback = func(_ gossh.ConnMetadata, client gossh.KeyboardInteractiveChallenge) (*gossh.Permissions, error) {
			questions, echos := []string{"Password: "}, []bool{false}
			if opts.kbdQuestions != nil {
				questions, echos = opts.kbdQuestions, opts.kbdEchos
			}
			answers, err := client("", "", questions, echos)
			s.mu.Lock()
			s.kbdAnswers = append(s.kbdAnswers, answers...)
			s.mu.Unlock()
			if err != nil {
				return nil, err
			}
			if len(answers) != len(questions) || len(answers) == 0 {
				return nil, errors.New("one answer per question expected")
			}
			return &gossh.Permissions{}, check([]byte(answers[len(answers)-1]))
		}
	}
	for _, k := range opts.hostKeys {
		s.cfg.AddHostKey(k)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s.ln = ln
	s.wg.Add(1)
	go s.serve()
	t.Cleanup(func() {
		_ = ln.Close()
		s.wg.Wait()
	})
	return s
}

func (s *testServer) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

// target returns a target for this server with the given credential.
func (s *testServer) target(credential string) connector.Target {
	return connector.Target{Name: "test", Host: "127.0.0.1", Port: s.port(), User: "tester", Credential: credential}
}

// forwardChannel connects a direct-tcpip channel to the address it asks
// for, as sshd does for ssh -W and ProxyJump.
func (s *testServer) forwardChannel(nc gossh.NewChannel) {
	var req struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := gossh.Unmarshal(nc.ExtraData(), &req); err != nil {
		_ = nc.Reject(gossh.ConnectionFailed, "bad request")
		return
	}
	addr := net.JoinHostPort(req.Host, strconv.Itoa(int(req.Port)))
	s.mu.Lock()
	s.forwarded = append(s.forwarded, addr)
	s.mu.Unlock()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		_ = nc.Reject(gossh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		_ = conn.Close()
		return
	}
	go gossh.DiscardRequests(reqs)
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(ch, conn); _ = ch.CloseWrite(); done <- struct{}{} }()
	go func() { _, _ = io.Copy(conn, ch); _ = conn.Close(); done <- struct{}{} }()
	<-done
	<-done
	_ = ch.Close()
	_ = conn.Close()
}

// forwards returns the addresses the server forwarded to.
func (s *testServer) forwards() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.forwarded...)
}

// users returns the users that logged in.
func (s *testServer) users() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.logins...)
}

func (s *testServer) received() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

func (s *testServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(conn)
		}()
	}
}

func (s *testServer) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	sconn, chans, reqs, err := gossh.NewServerConn(conn, s.cfg)
	if err != nil {
		return
	}
	defer func() { _ = sconn.Close() }()
	go gossh.DiscardRequests(reqs)
	var wg sync.WaitGroup
	s.mu.Lock()
	s.logins = append(s.logins, sconn.User())
	s.mu.Unlock()
	for nc := range chans {
		if nc.ChannelType() == "direct-tcpip" && s.opts.forward {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s.forwardChannel(nc)
			}()
			continue
		}
		if nc.ChannelType() != "session" {
			_ = nc.Reject(gossh.UnknownChannelType, "only sessions")
			continue
		}
		ch, chReqs, err := nc.Accept()
		if err != nil {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.handleSession(ch, chReqs)
		}()
	}
	wg.Wait()
}

func (s *testServer) handleSession(ch gossh.Channel, reqs <-chan *gossh.Request) {
	defer func() { _ = ch.Close() }()
	closed := make(chan struct{})
	started := make(chan string, 1)
	go func() {
		defer close(closed)
		for req := range reqs {
			if req.Type != "exec" {
				_ = req.Reply(false, nil)
				continue
			}
			var payload struct{ Command string }
			if err := gossh.Unmarshal(req.Payload, &payload); err != nil {
				_ = req.Reply(false, nil)
				continue
			}
			_ = req.Reply(true, nil)
			select {
			case started <- payload.Command:
			default:
			}
		}
	}()
	var cmd string
	select {
	case cmd = <-started:
	case <-closed:
		return
	}
	s.mu.Lock()
	s.commands = append(s.commands, cmd)
	s.mu.Unlock()

	status := s.runCommand(cmd, ch, closed)
	_, _ = ch.SendRequest("exit-status", false, gossh.Marshal(struct{ Status uint32 }{status}))
}

// fakeSudoCommand matches the command that runs a script under sudo
// with the sudo password, and captures its prompt and marker.
// The command must remove sudo's recorded authentication when it ends.
var fakeSudoCommand = regexp.MustCompile(`^trap 'sudo -K' EXIT; trap 'exit 129' HUP INT TERM; sudo -S -p '([^']+)' -v && \{ printf '%s\\n' (\S+) >&2; sudo -n sh -s; \}$`)

// rootMarkerLine is the line Lemano puts first in a script run under sudo
// with the password.
var rootMarkerLine = regexp.MustCompile(`^printf '%s\\n' (\S+) >&2$`)

// fakeSudo behaves as sudo -S does: it prints the prompt on standard
// error, reads one line as the password, and on a match prints the marker
// and runs the rest of standard input as root; on a mismatch it says so,
// asks again, and gives up when standard input ends.
func (s *testServer) fakeSudo(prompt, marker string, ch gossh.Channel, closed <-chan struct{}) uint32 {
	in := bufio.NewReader(ch)
	if s.opts.sudoPrompt != "" {
		prompt = s.opts.sudoPrompt
	}
	for try := 0; try < 3; try++ {
		_, _ = io.WriteString(ch.Stderr(), prompt)
		line, err := in.ReadString('\n')
		if err != nil {
			_, _ = io.WriteString(ch.Stderr(), "\nsudo: no password was provided\n")
			return 1
		}
		line = strings.TrimSuffix(line, "\n")
		s.mu.Lock()
		s.sudoTries = append(s.sudoTries, line)
		s.mu.Unlock()
		if s.opts.sudoPassword != "" && line == s.opts.sudoPassword {
			_, _ = fmt.Fprintln(ch.Stderr(), marker)
			if s.opts.sudoNoCache {
				_, _ = fmt.Fprintln(ch.Stderr(), "sudo: a password is required")
				return 1
			}
			script, err := io.ReadAll(in)
			if err != nil {
				return 1
			}
			// The root shell runs the marker line as sh would.
			first, rest, _ := bytes.Cut(script, []byte("\n"))
			if m := rootMarkerLine.FindSubmatch(first); m != nil {
				_, _ = fmt.Fprintln(ch.Stderr(), string(m[1]))
			} else {
				rest = script
			}
			return interpret(rest, ch, true, closed)
		}
		_, _ = io.WriteString(ch.Stderr(), "Sorry, try again.\n")
	}
	return 1
}

func (s *testServer) runCommand(cmd string, ch gossh.Channel, closed <-chan struct{}) uint32 {
	if m := fakeSudoCommand.FindStringSubmatch(cmd); m != nil {
		return s.fakeSudo(m[1], m[2], ch, closed)
	}
	var root bool
	switch cmd {
	case shellCommand:
		root = s.opts.loginRoot
	case sudoCommand:
		if !s.opts.loginRoot && !s.opts.sudoAllowed {
			_, _ = fmt.Fprintln(ch.Stderr(), "sudo: a password is required")
			return 1
		}
		root = true
	default:
		_, _ = fmt.Fprintf(ch.Stderr(), "sh: %s: not found\n", cmd)
		return 127
	}
	script, err := io.ReadAll(ch)
	if err != nil {
		return 1
	}
	switch string(script) {
	case probeLogin:
		_, _ = fmt.Fprintln(ch, probePrefix+s.answer(false))
		return 0
	case probeSudo:
		_, _ = fmt.Fprintln(ch, probePrefix+s.answer(true))
		return 0
	}
	return interpret(script, ch, root, closed)
}

func (s *testServer) answer(trySudo bool) string {
	switch {
	case s.opts.loginRoot:
		return "root"
	case trySudo && s.opts.sudoAllowed:
		return "sudo"
	default:
		return "user"
	}
}

func interpret(script []byte, ch gossh.Channel, root bool, closed <-chan struct{}) uint32 {
	sc := bufio.NewScanner(bytes.NewReader(script))
	for sc.Scan() {
		word, arg, _ := strings.Cut(sc.Text(), " ")
		switch word {
		case "":
		case "echo":
			if _, err := fmt.Fprintln(ch, arg); err != nil {
				return 141
			}
		case "err":
			_, _ = fmt.Fprintln(ch.Stderr(), arg)
		case "big":
			n, _ := strconv.Atoi(arg)
			if _, err := io.Copy(ch, io.LimitReader(&patternReader{}, int64(n))); err != nil {
				return 141
			}
		case "bigerr":
			n, _ := strconv.Atoi(arg)
			_, _ = io.Copy(ch.Stderr(), io.LimitReader(&patternReader{}, int64(n)))
		case "whoami":
			who := "user"
			if root {
				who = "root"
			}
			_, _ = fmt.Fprintln(ch, who)
		case "sleep":
			var timeout <-chan time.Time
			if d, err := time.ParseDuration(arg); err == nil {
				timeout = time.After(d)
			}
			select {
			case <-timeout:
			case <-closed:
				return 129
			}
		case "exit":
			n, _ := strconv.ParseUint(arg, 10, 8)
			return uint32(n)
		default:
			_, _ = fmt.Fprintf(ch.Stderr(), "unknown command %q\n", word)
			return 2
		}
	}
	return 0
}

// patternReader yields the bytes 0, 1, ..., 250, 0, 1, ...: a period that
// does not divide common buffer sizes, so a dropped or repeated chunk
// shows.
type patternReader struct{ next byte }

func (p *patternReader) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = p.next
		p.next++
		if p.next == 251 {
			p.next = 0
		}
	}
	return len(b), nil
}

func pattern(n int) []byte {
	b := make([]byte, n)
	_, _ = (&patternReader{}).Read(b)
	return b
}

// silentListener accepts TCP connections and never speaks SSH, so a
// handshake waits until the connect timeout.
func silentListener(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().(*net.TCPAddr).Port
}

// closedPort returns a loopback port with nothing listening.
func closedPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// writeKeyFile writes a private key with the given mode into a fresh
// temporary directory.
func writeKeyFile(t *testing.T, pemBytes []byte, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "id_test")
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

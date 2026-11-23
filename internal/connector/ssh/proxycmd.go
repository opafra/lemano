// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

// maxProxyStderr is how much of a proxy command's standard error is kept.
const maxProxyStderr = 4 << 10

// proxyExitGrace is how long a failed handshake waits for its proxy
// command to exit, to report the command's own status rather than a
// broken connection.
const proxyExitGrace = 2 * time.Second

// connectionLost reports whether a failed handshake ended because the
// connection did, which is when the proxy command's own status explains
// it. Any other failure is the peer's and is reported as it is.
func connectionLost(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, os.ErrClosed)
}

// expandProxyCommand replaces the tokens ssh_config(5) defines for
// ProxyCommand: %h (the host name), %n (the host as given), %p (the
// port), %r (the remote user) and %%. The values are put into a shell
// command line, so they are refused unless they are made of characters a
// shell never interprets.
func expandProxyCommand(cmd string, ep endpoint) (string, error) {
	port := ep.hop.Port
	if port == 0 {
		port = connector.DefaultPort
	}
	values := map[byte]string{
		'h': strings.ToLower(ep.hop.Host),
		'n': ep.original,
		'p': strconv.Itoa(port),
		'r': ep.hop.Login(),
	}
	var b strings.Builder
	for i := 0; i < len(cmd); i++ {
		if cmd[i] != '%' {
			b.WriteByte(cmd[i])
			continue
		}
		if i+1 == len(cmd) {
			return "", errors.New("proxy command ends with a lone %")
		}
		i++
		if cmd[i] == '%' {
			b.WriteByte('%')
			continue
		}
		v, ok := values[cmd[i]]
		if !ok {
			return "", fmt.Errorf("proxy command uses the token %%%c; only %%h, %%n, %%p, %%r and %%%% are defined", cmd[i])
		}
		if !shellSafe(v) {
			return "", fmt.Errorf("proxy command token %%%c: the value has characters a shell would interpret", cmd[i])
		}
		b.WriteString(v)
	}
	return b.String(), nil
}

// shellSafe reports whether s holds only letters, digits and "._-@:+".
func shellSafe(s string) bool {
	for _, r := range s {
		if !isAlnumRune(r) && !strings.ContainsRune("._-@:+", r) {
			return false
		}
	}
	return s != ""
}

func isAlnumRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// proxyConn is the connection a proxy command carries: what is written
// goes to its standard input, what it prints is read. Closing it kills
// the command and everything it started.
type proxyConn struct {
	address string
	cmd     *exec.Cmd
	r, w    *os.File // our ends of the pipes
	stderr  *cappedBuffer

	done    chan struct{} // closed when the command has exited
	waitErr error

	closeOnce sync.Once
	// stopped is set when Close ended a command that was still running.
	stopped atomic.Bool
}

// handshakeConn is what a handshake gets in place of a proxy command's
// connection: the SSH library closes its connection when the handshake
// fails, which would kill a command that is only closing its output
// before it exits, and make its own status unreadable. Close does
// nothing until settle; the caller closes the command itself.
type handshakeConn struct {
	*proxyConn
	settled atomic.Bool
}

// settle lets Close act, once the handshake has succeeded.
func (h *handshakeConn) settle() { h.settled.Store(true) }

func (h *handshakeConn) Close() error {
	if !h.settled.Load() {
		return nil
	}
	return h.proxyConn.Close()
}

var _ net.Conn = (*proxyConn)(nil)

// startProxy runs the endpoint's proxy command with the user's shell, as
// "exec <command>" so that no shell is left in between, in a session of
// its own. Nothing about the command goes into errors.
func startProxy(ctx context.Context, ep endpoint) (*proxyConn, error) {
	address := ep.hop.Address()
	line, err := expandProxyCommand(ep.hop.ProxyCommand, ep)
	if err != nil {
		return nil, &connector.ProxyCommandError{Address: address, ExitStatus: -1, Err: err}
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, &connector.ProxyCommandError{Address: address, ExitStatus: -1, Err: err}
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		closeAll(inR, inW)
		return nil, &connector.ProxyCommandError{Address: address, ExitStatus: -1, Err: err}
	}
	// The command comes from the operator's own ssh configuration or
	// target file, and runs as the operator would run it with ssh.
	cmd := exec.Command(shell, "-c", "exec "+line) //nolint:gosec // see above
	connector.DetachCommand(cmd)
	// A child that keeps standard error open must not hold Wait.
	cmd.WaitDelay = time.Second
	stderr := &cappedBuffer{limit: maxProxyStderr}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, stderr
	if err := cmd.Start(); err != nil {
		closeAll(inR, inW, outR, outW)
		return nil, &connector.ProxyCommandError{Address: address, ExitStatus: -1, Err: errors.New("could not start the shell " + shell)}
	}
	// The child holds its own copies of these ends.
	closeAll(inR, outW)
	p := &proxyConn{address: address, cmd: cmd, r: outR, w: inW, stderr: stderr, done: make(chan struct{})}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	if ctx.Err() != nil {
		_ = p.Close()
		return nil, context.Cause(ctx)
	}
	return p, nil
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}

func (p *proxyConn) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p *proxyConn) Write(b []byte) (int, error) { return p.w.Write(b) }

// Close kills the command and its children, closes the pipes and waits
// for the command to be reaped.
func (p *proxyConn) Close() error {
	p.closeOnce.Do(func() {
		_ = p.w.Close()
		select {
		case <-p.done:
		default:
			p.stopped.Store(true)
		}
		_ = connector.KillCommand(p.cmd)
		_ = p.r.Close()
		<-p.done
	})
	return nil
}

// exitError waits up to grace for the command to exit, and returns what
// it says about the failure: its exit status and the start of its
// standard error. Nil means it is still running, or that Close ended it:
// its status then says nothing about the command.
func (p *proxyConn) exitError(grace time.Duration) error {
	select {
	case <-p.done:
	default:
		select {
		case <-p.done:
		case <-time.After(grace):
			return nil
		}
	}
	if p.stopped.Load() {
		return nil
	}
	e := &connector.ProxyCommandError{Address: p.address, ExitStatus: -1, Stderr: connector.EscapeDiagnostic(p.stderr.Bytes())}
	var exit *exec.ExitError
	switch {
	case p.waitErr == nil:
		e.ExitStatus = 0
	case errors.As(p.waitErr, &exit):
		e.ExitStatus = exit.ExitCode()
	}
	return e
}

func (p *proxyConn) LocalAddr() net.Addr  { return placeholderAddr }
func (p *proxyConn) RemoteAddr() net.Addr { return placeholderAddr }

func (p *proxyConn) SetDeadline(t time.Time) error {
	return errors.Join(p.r.SetDeadline(t), p.w.SetDeadline(t))
}
func (p *proxyConn) SetReadDeadline(t time.Time) error  { return p.r.SetReadDeadline(t) }
func (p *proxyConn) SetWriteDeadline(t time.Time) error { return p.w.SetWriteDeadline(t) }

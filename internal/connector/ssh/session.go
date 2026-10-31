// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// The commands sent to the login shell. The script itself always arrives
// on standard input, so the login shell only ever parses these fixed
// strings, and nothing is written to the target's disk.
const (
	shellCommand = "sh -s"
	sudoCommand  = "sudo -n sh -s"
)

// closeGrace is how long Run waits for a cancelled command's channel to
// close before closing the whole connection. A host that stopped answering
// would otherwise hold Run until the pass timeout.
const closeGrace = 5 * time.Second

// probePrefix marks the probe's answer, so that output from the login
// user's shell start-up files cannot be mistaken for it.
const probePrefix = "lemano-privilege:"

// The probes learn whether the login is root and whether sudo -n works,
// before the real script runs. The sudo check runs exactly the command
// the script will run, with empty input, so a sudoers rule that allows
// only "sh" answers the same way for both.
const (
	probeLogin = `if [ "$(id -u)" -eq 0 ]; then echo ` + probePrefix + `root; else echo ` + probePrefix + `user; fi
`
	probeSudo = `if [ "$(id -u)" -eq 0 ]; then echo ` + probePrefix + `root
elif sudo -n sh -s </dev/null >/dev/null 2>&1; then echo ` + probePrefix + `sudo
else echo ` + probePrefix + `user; fi
`
)

// maxProbeOutput bounds what is kept of the probe's output.
const maxProbeOutput = 4 << 10

type session struct {
	client  *gossh.Client
	route   *route
	address string
	user    string
	// sudoPassword is the target's sudo password, nil without one;
	// loginPassword reports that the login used the password.
	sudoPassword  *sudoPassword
	loginPassword bool
	hostKey       connector.HostKey
	timeouts      connector.Timeouts
	passDeadline  time.Time
	passTimer     *time.Timer

	mu        sync.Mutex // guards the probe results
	loginRoot *bool
	sudoOK    *bool
}

var _ connector.Session = (*session)(nil)

func (s *session) HostKey() connector.HostKey { return s.hostKey }

// closeConn closes the connection to the target and, when it was reached
// through jump hosts or a proxy command, every connection on the way.
func (s *session) closeConn() error {
	if s.route != nil {
		return s.route.Close()
	}
	err := s.client.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (s *session) Close() error {
	s.passTimer.Stop()
	s.sudoPassword.wipe()
	return s.closeConn()
}

// Run runs the script under the pass deadline and the command timeout
// (or the request's own timeout). The privilege probe, when needed,
// counts against the same timeout.
func (s *session) Run(ctx context.Context, req connector.Request) (connector.Result, error) {
	ctx, cancelPass := connector.WithDeadline(ctx, connector.PhasePass, s.passDeadline, s.timeouts.Pass)
	defer cancelPass()
	limit := s.timeouts.Command
	if req.Timeout > 0 {
		limit = req.Timeout
	}
	ctx, cancel := connector.WithTimeout(ctx, connector.PhaseCommand, limit)
	defer cancel()

	priv, how, err := s.privilege(ctx, req.Sudo)
	if err != nil {
		return connector.Result{}, err
	}
	stdout := req.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	if how == runSudoPassword {
		return s.execSudoPassword(ctx, req.Script, stdout)
	}
	cmd := shellCommand
	if how == runSudo {
		cmd = sudoCommand
	}
	res, err := s.exec(ctx, cmd, req.Script, stdout)
	if err != nil {
		return connector.Result{}, err
	}
	res.Privilege = priv
	return res, nil
}

var _ connector.ConcurrentSession = (*session)(nil)

// Concurrency probes the target's privilege when not done yet, and allows
// connector.MaxConcurrentScripts scripts at once, or one under sudo with
// the password: "sudo -K" at the end of one script would remove the
// authentication another has recorded but not yet used, and each script
// would send the password again.
func (s *session) Concurrency(ctx context.Context, mode connector.SudoMode) (int, error) {
	ctx, cancelPass := connector.WithDeadline(ctx, connector.PhasePass, s.passDeadline, s.timeouts.Pass)
	defer cancelPass()
	ctx, cancel := connector.WithTimeout(ctx, connector.PhaseCommand, s.timeouts.Command)
	defer cancel()
	_, how, err := s.privilege(ctx, mode)
	if err != nil {
		return 0, err
	}
	if how == runSudoPassword {
		return 1, nil
	}
	return connector.MaxConcurrentScripts, nil
}

// How a script is run.
type runHow int

const (
	runShell        runHow = iota // as the login user (or root, the login)
	runSudo                       // under sudo -n
	runSudoPassword               // under sudo, given the sudo password
)

// privilege decides how to run the script and what privilege it gets,
// probing the target once per session. sudo -n comes first; the sudo
// password is used only where sudo -n is refused.
func (s *session) privilege(ctx context.Context, mode connector.SudoMode) (connector.Privilege, runHow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	trySudo := mode != connector.SudoNever
	if s.loginRoot == nil || (trySudo && !*s.loginRoot && s.sudoOK == nil) {
		if err := s.probe(ctx, trySudo); err != nil {
			return "", runShell, err
		}
	}
	switch {
	case *s.loginRoot:
		return connector.PrivilegeRoot, runShell, nil
	case !trySudo:
		return connector.PrivilegeUser, runShell, nil
	case *s.sudoOK:
		return connector.PrivilegeRoot, runSudo, nil
	case s.sudoPassword != nil:
		return connector.PrivilegeRoot, runSudoPassword, nil
	case mode == connector.SudoRequired:
		return "", runShell, fmt.Errorf("run on %s: %w", s.address, connector.ErrSudoNotPermitted)
	default:
		return connector.PrivilegeUser, runShell, nil
	}
}

// PasswordsUsed reports whether the login used the password and whether
// a script ran under sudo with the sudo password.
func (s *session) PasswordsUsed() (login, sudo bool) {
	if sp := s.sudoPassword; sp != nil {
		sp.mu.Lock()
		sudo = sp.used
		sp.mu.Unlock()
	}
	return s.loginPassword, sudo
}

// probe runs a probe script and records its answer. The caller holds s.mu.
func (s *session) probe(ctx context.Context, trySudo bool) error {
	script := probeLogin
	if trySudo {
		script = probeSudo
	}
	out := &cappedBuffer{limit: maxProbeOutput}
	res, err := s.exec(ctx, shellCommand, []byte(script), out)
	if err != nil {
		return fmt.Errorf("privilege probe: %w", err)
	}
	if res.ExitStatus != 0 {
		return fmt.Errorf("privilege probe on %s: exit status %d", s.address, res.ExitStatus)
	}
	answer, err := parseProbe(out.Bytes())
	if err != nil {
		return fmt.Errorf("privilege probe on %s: %w", s.address, err)
	}
	root := answer == "root"
	s.loginRoot = &root
	if trySudo {
		ok := answer == "sudo"
		s.sudoOK = &ok
	}
	return nil
}

// parseProbe returns the answer on the last marked line of the probe's
// output; start-up files of the login shell may print before it.
func parseProbe(out []byte) (string, error) {
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		answer, ok := strings.CutPrefix(strings.TrimRight(lines[i], "\r"), probePrefix)
		if !ok {
			continue
		}
		switch answer {
		case "root", "sudo", "user":
			return answer, nil
		}
		break
	}
	return "", errors.New("unexpected output")
}

// execResult carries the outcome of one channel out of its goroutine.
type execResult struct {
	res connector.Result
	err error
}

// exec runs cmd with stdin on a new channel and waits for it, or for ctx.
// It returns only once the channel's output has been fully copied, so
// stdout is never written after it returns.
func (s *session) exec(ctx context.Context, cmd string, stdin []byte, stdout io.Writer) (connector.Result, error) {
	if ctx.Err() != nil {
		return connector.Result{}, context.Cause(ctx)
	}
	ctx, abort := context.WithCancelCause(ctx)
	defer abort(nil)

	var (
		chMu sync.Mutex
		ch   *gossh.Session
	)
	stderr := &cappedBuffer{limit: connector.MaxStderr}
	done := make(chan execResult, 1)
	go func() {
		sess, err := s.client.NewSession()
		if err != nil {
			done <- execResult{err: err}
			return
		}
		chMu.Lock()
		ch = sess
		chMu.Unlock()
		defer func() { _ = sess.Close() }() // the channel is usually closed by then
		sess.Stdin = bytes.NewReader(stdin)
		sess.Stdout = &abortingWriter{w: stdout, abort: abort}
		sess.Stderr = stderr
		var res connector.Result
		err = sess.Run(cmd)
		var exitErr *gossh.ExitError
		if errors.As(err, &exitErr) {
			res.ExitStatus = exitErr.ExitStatus()
			res.ExitSignal = exitErr.Signal()
			err = nil
		}
		done <- execResult{res: res, err: err}
	}()

	var r execResult
	select {
	case r = <-done:
	case <-ctx.Done():
		// Close this command's channel; the connection stays usable for
		// the next script unless the host does not answer.
		chMu.Lock()
		if ch != nil {
			_ = ch.Close()
		} else {
			_ = s.closeConn()
		}
		chMu.Unlock()
		select {
		case r = <-done:
		case <-time.After(closeGrace):
			_ = s.closeConn()
			r = <-done
		}
	}

	if ctx.Err() != nil {
		return connector.Result{}, context.Cause(ctx)
	}
	if r.err != nil {
		if !time.Now().Before(s.passDeadline) {
			return connector.Result{}, &connector.TimeoutError{Phase: connector.PhasePass, Limit: s.timeouts.Pass}
		}
		return connector.Result{}, fmt.Errorf("run on %s: %w", s.address, r.err)
	}
	r.res.Stderr, r.res.StderrTruncated = stderr.result()
	return r.res, nil
}

// abortingWriter cancels the run when the caller's writer fails, so a
// consumer that gives up does not leave the script blocked until a
// timeout.
type abortingWriter struct {
	w     io.Writer
	abort context.CancelCauseFunc
}

func (a *abortingWriter) Write(p []byte) (int, error) {
	n, err := a.w.Write(p)
	if err != nil {
		a.abort(fmt.Errorf("write script output: %w", err))
	}
	return n, err
}

// cappedBuffer keeps the first limit bytes written to it and drops the
// rest without failing, so the channel keeps draining.
type cappedBuffer struct {
	mu        sync.Mutex
	limit     int
	buf       bytes.Buffer
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.limit - b.buf.Len(); room < len(p) {
		b.truncated = true
		b.buf.Write(p[:max(room, 0)])
	} else {
		b.buf.Write(p)
	}
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}

func (b *cappedBuffer) result() ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes()), b.truncated
}

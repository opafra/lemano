// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package fake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

// ErrNoResponse is returned by Run when a target's recorded responses are
// used up.
var ErrNoResponse = errors.New("fake: no recorded response left")

// ErrClosed is returned by Run on a closed session.
var ErrClosed = errors.New("fake: session closed")

// Host is the recorded behaviour of one target.
type Host struct {
	// HostKey is the key the target presents.
	HostKey connector.HostKey
	// OpenErr, if set, is returned by Open, for example a
	// [*connector.ChangedHostKeyError].
	OpenErr error
	// Responses are replayed in order, one per Run, across sessions.
	Responses []Response
}

// Response is the recorded outcome of one script.
type Response struct {
	// Stdout is streamed to the request's Stdout before Delay starts.
	Stdout []byte
	// Stderr is returned in the result, capped at connector.MaxStderr.
	Stderr []byte
	// ExitStatus is the script's exit status.
	ExitStatus int
	// Privilege is the privilege the script ran with; empty means root.
	// With connector.SudoRequired, PrivilegeUser fails with
	// connector.ErrSudoNotPermitted.
	Privilege connector.Privilege
	// Delay is how long the script runs after its output. If it outlasts
	// the command or pass timeout, Run returns a connector.TimeoutError.
	Delay time.Duration
	// Err, if set, is returned by Run after Stdout and Delay.
	Err error
}

// Call is one Run the fake received.
type Call struct {
	// Target is the target's name.
	Target string
	// Script is a copy of the script.
	Script []byte
	// Sudo is the requested sudo mode.
	Sudo connector.SudoMode
	// Timeout is the request's own timeout.
	Timeout time.Duration
}

// Connector replays recorded behaviour. The zero value has no targets;
// its methods are safe for concurrent use.
type Connector struct {
	mu    sync.Mutex
	hosts map[string]*hostState
	calls []Call
}

type hostState struct {
	host Host
	next int
}

var _ connector.Connector = (*Connector)(nil)

// New returns a Connector with no targets.
func New() *Connector { return &Connector{} }

// Add registers the behaviour of the target with the given name,
// replacing any earlier registration.
func (c *Connector) Add(name string, h Host) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.hosts == nil {
		c.hosts = map[string]*hostState{}
	}
	c.hosts[name] = &hostState{host: h}
}

// Calls returns the scripts run so far, in order.
func (c *Connector) Calls() []Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Call, len(c.calls))
	copy(out, c.calls)
	return out
}

// Open returns a session for a registered target, or the target's OpenErr.
// An unregistered target is unreachable.
func (c *Connector) Open(ctx context.Context, t connector.Target) (connector.Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	h, ok := c.hosts[t.Name]
	c.mu.Unlock()
	if !ok {
		return nil, &connector.UnreachableError{Address: t.Address(), Err: fmt.Errorf("fake: target %q not registered", t.Name)}
	}
	if h.host.OpenErr != nil {
		return nil, h.host.OpenErr
	}
	timeouts := t.Timeouts.WithDefaults()
	return &session{
		c:            c,
		name:         t.Name,
		hostKey:      h.host.HostKey,
		timeouts:     timeouts,
		passDeadline: time.Now().Add(timeouts.Pass),
	}, nil
}

type session struct {
	c            *Connector
	name         string
	hostKey      connector.HostKey
	timeouts     connector.Timeouts
	passDeadline time.Time

	mu     sync.Mutex
	closed bool
}

func (s *session) HostKey() connector.HostKey { return s.hostKey }

func (s *session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *session) Run(ctx context.Context, req connector.Request) (connector.Result, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return connector.Result{}, ErrClosed
	}
	ctx, cancelPass := connector.WithDeadline(ctx, connector.PhasePass, s.passDeadline, s.timeouts.Pass)
	defer cancelPass()
	limit := s.timeouts.Command
	if req.Timeout > 0 {
		limit = req.Timeout
	}
	ctx, cancel := connector.WithTimeout(ctx, connector.PhaseCommand, limit)
	defer cancel()
	if ctx.Err() != nil {
		return connector.Result{}, context.Cause(ctx)
	}

	resp, err := s.next(req)
	if err != nil {
		return connector.Result{}, err
	}
	priv := resp.Privilege
	if priv == "" {
		priv = connector.PrivilegeRoot
	}
	if req.Sudo == connector.SudoRequired && priv == connector.PrivilegeUser {
		return connector.Result{}, fmt.Errorf("run on %s: %w", s.name, connector.ErrSudoNotPermitted)
	}
	if req.Stdout != nil && len(resp.Stdout) > 0 {
		if _, err := io.Copy(req.Stdout, bytes.NewReader(resp.Stdout)); err != nil {
			return connector.Result{}, fmt.Errorf("write script output: %w", err)
		}
	}
	if resp.Delay > 0 {
		timer := time.NewTimer(resp.Delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return connector.Result{}, context.Cause(ctx)
		}
	}
	if resp.Err != nil {
		return connector.Result{}, resp.Err
	}
	stderr := resp.Stderr
	truncated := len(stderr) > connector.MaxStderr
	if truncated {
		stderr = stderr[:connector.MaxStderr]
	}
	return connector.Result{
		ExitStatus:      resp.ExitStatus,
		Privilege:       priv,
		Stderr:          bytes.Clone(stderr),
		StderrTruncated: truncated,
	}, nil
}

// next records the call and takes the target's next response.
func (s *session) next(req connector.Request) (Response, error) {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	s.c.calls = append(s.c.calls, Call{Target: s.name, Script: bytes.Clone(req.Script), Sudo: req.Sudo, Timeout: req.Timeout})
	h := s.c.hosts[s.name]
	if h == nil || h.next >= len(h.host.Responses) {
		return Response{}, fmt.Errorf("target %s: %w", s.name, ErrNoResponse)
	}
	resp := h.host.Responses[h.next]
	h.next++
	return resp, nil
}

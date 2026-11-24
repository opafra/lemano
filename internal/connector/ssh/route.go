// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// endpoint is one SSH server on the way to a target: a jump host, or the
// target itself at the end.
type endpoint struct {
	hop connector.Hop
	// cred is the target file's credential for the target; jump hosts
	// get the agent and their own identity files.
	cred connector.Credential
	// fallback, for a jump host, is the target's own credential when the
	// target file states a key: it is offered last, so that a target file
	// alone can reach a jump host that takes the same key.
	fallback connector.Credential
	// original is the host as given, for the %n of a proxy command.
	original string
	// connect bounds the TCP connection (or the proxy), the key exchange
	// and the authentication of this endpoint.
	connect time.Duration
	// index is the jump host's position from 1, 0 for the target; count
	// the number of jump hosts.
	index, count int
	// password, for the target, offers its login password after the
	// keys; nil for keys only.
	password *passwordAuth
	// expected, for the target, are the fingerprints of the host keys its
	// settings name; empty accepts any key under the pinning rules.
	expected []string
}

// isJump reports whether the endpoint is a jump host.
func (ep endpoint) isJump() bool { return ep.index > 0 }

// wrap marks an error of a jump host as such, so that the message and the
// caller name the hop.
func (ep endpoint) wrap(err error) error {
	if err == nil || !ep.isJump() {
		return err
	}
	var ctxErr *connector.TimeoutError
	if errors.As(err, &ctxErr) && ctxErr.Phase == connector.PhasePass {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return &connector.JumpHostError{Address: ep.hop.Address(), Index: ep.index, Count: ep.count, Err: err}
}

// endpoints lists the servers to go through to reach t, the target last.
func endpoints(t connector.Target, cred connector.Credential, timeouts connector.Timeouts) ([]endpoint, error) {
	hops, err := t.Route()
	if err != nil {
		return nil, fmt.Errorf("target %s: %w", t.Name, err)
	}
	eps := make([]endpoint, 0, len(hops)+1)
	agent := connector.Credential{Kind: connector.CredentialAgent}
	for i, h := range hops {
		connect := timeouts.Connect
		if h.ConnectTimeout > 0 && h.ConnectTimeout < connect {
			connect = h.ConnectTimeout
		}
		eps = append(eps, endpoint{hop: h, cred: agent, fallback: cred, original: h.Host, connect: connect, index: i + 1, count: len(hops)})
	}
	original := t.OriginalHost
	if original == "" {
		original = t.Host
	}
	expected, err := connector.ParseHostKeys(t.HostKeys)
	if err != nil {
		return nil, fmt.Errorf("target %s: %w", t.Name, err)
	}
	eps = append(eps, endpoint{hop: t.Hop(), cred: cred, original: original, connect: timeouts.Connect, count: len(hops), expected: expected})
	return eps, nil
}

// route is the chain of connections to a target: one SSH client per
// endpoint, each reached through the one before, and the proxy command
// that carries the first, if any.
type route struct {
	mu      sync.Mutex
	clients []*gossh.Client
	proxy   *proxyConn
	closed  bool
}

// final is the client connected to the target.
func (r *route) final() *gossh.Client { return r.clients[len(r.clients)-1] }

// Close closes the target's connection, then each jump host's back to the
// first, then the proxy command. It is safe to call more than once.
func (r *route) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	var errs []error
	for i := len(r.clients) - 1; i >= 0; i-- {
		if err := r.clients[i].Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	if r.proxy != nil {
		errs = append(errs, r.proxy.Close())
	}
	return errors.Join(errs...)
}

// rawConn opens the byte stream to endpoint i of eps: a TCP connection or
// a proxy command for the first, a forwarded channel through the jump
// host before it for the others. Nothing is authenticated yet.
func (c *Connector) rawConn(ctx context.Context, r *route, eps []endpoint, i int) (net.Conn, error) {
	ep := eps[i]
	if i == 0 {
		if ep.hop.ProxyCommand != "" {
			p, err := startProxy(ctx, ep)
			if err != nil {
				return nil, err
			}
			return p, nil
		}
		return dial(ctx, ep.hop.Address())
	}
	conn, err := r.clients[i-1].DialContext(ctx, "tcp", ep.hop.Address())
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, &connector.UnreachableError{Address: ep.hop.Address(), Err: fmt.Errorf("through jump host %s: %w", eps[i-1].hop.Address(), err)}
	}
	return conn, nil
}

// connect opens the whole route to the last of eps, checking every host
// key against the known hosts file, and returns it with the target's
// host key. Each endpoint has its own connect timeout within ctx.
func (c *Connector) connect(ctx context.Context, eps []endpoint) (*route, *hostKeyCheck, error) {
	r := &route{}
	var check *hostKeyCheck
	for i, ep := range eps {
		cctx, cancel := connector.WithTimeout(ctx, connector.PhaseConnect, ep.connect)
		client, chk, err := c.connectOne(cctx, r, eps, i)
		cancel()
		if err != nil {
			_ = r.Close()
			return nil, nil, ep.wrap(err)
		}
		r.mu.Lock()
		r.clients = append(r.clients, client)
		r.mu.Unlock()
		check = chk
	}
	return r, check, nil
}

// connectOne opens and authenticates endpoint i.
func (c *Connector) connectOne(ctx context.Context, r *route, eps []endpoint, i int) (*gossh.Client, *hostKeyCheck, error) {
	ep := eps[i]
	address := ep.hop.Address()
	plan, err := c.authFor(ctx, ep)
	if err != nil {
		return nil, nil, err
	}
	defer plan.release()
	pinned, err := c.pinnedKeys(address)
	if err != nil {
		return nil, nil, err
	}
	if err := refuseUnexpectedPins(ep, address, pinned, c.knownHosts); err != nil {
		return nil, nil, err
	}
	conn, err := c.rawConn(ctx, r, eps, i)
	if err != nil {
		return nil, nil, err
	}
	if p, ok := conn.(*proxyConn); ok {
		r.proxy = p
	}
	check := &hostKeyCheck{c: c, address: address, expected: ep.expected}
	var auth []gossh.AuthMethod
	if len(plan.signers) > 0 {
		auth = append(auth, gossh.PublicKeys(plan.signers...))
	}
	if ep.password != nil {
		// Asked only after the host key callback accepted the key.
		auth = append(auth, ep.password.methods()...)
	}
	cfg := &gossh.ClientConfig{
		User:              ep.hop.Login(),
		Auth:              auth,
		HostKeyCallback:   check.callback,
		HostKeyAlgorithms: hostKeyAlgorithms(pinned),
	}
	// The handshake has no context of its own: closing the connection
	// interrupts it when ctx ends.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	hsConn := conn
	var hs *handshakeConn
	if p, ok := conn.(*proxyConn); ok {
		hs = &handshakeConn{proxyConn: p}
		hsConn = hs
	}
	sshConn, chans, reqs, err := gossh.NewClientConn(hsConn, address, cfg)
	interrupted := !stop()
	if err != nil || interrupted {
		if p, ok := conn.(*proxyConn); ok && connectionLost(err) && check.err == nil && ctx.Err() == nil {
			if perr := p.exitError(proxyExitGrace); perr != nil {
				_ = conn.Close()
				return nil, nil, perr
			}
		}
		_ = conn.Close()
		if sshConn != nil {
			_ = sshConn.Close()
		}
		return nil, nil, classifyHandshakeError(ctx, err, check, address, plan)
	}
	if hs != nil {
		hs.settle()
	}
	return gossh.NewClient(sshConn, chans, reqs), check, nil
}

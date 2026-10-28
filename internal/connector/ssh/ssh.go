// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

// Config configures a [Connector].
type Config struct {
	// KnownHostsPath is the known hosts file that pins host keys. It is
	// required; [DefaultKnownHostsPath] gives the usual location.
	KnownHostsPath string
	// AcceptNewHostKey pins the key of a target that has none pinned,
	// instead of refusing it. A changed key is refused either way.
	AcceptNewHostKey bool
	// Secrets resolves secret:// credentials. Nil means none is
	// configured and such credentials fail with [ErrNoSecretProvider].
	Secrets SecretResolver
	// LookupEnv reads environment variables for env: credentials and
	// SSH_AUTH_SOCK. Nil means [os.LookupEnv].
	LookupEnv func(string) (string, bool)
	// Passwords resolves the login and sudo password references of
	// targets. Nil makes a target with a password fail.
	Passwords connector.PasswordSource
}

// Connector opens SSH sessions. Use one Connector per known hosts file in
// a process: it serialises the file's reads and writes. Its methods are
// safe for concurrent use.
type Connector struct {
	knownHosts string
	acceptNew  bool
	secrets    SecretResolver
	lookupEnv  func(string) (string, bool)
	passwords  connector.PasswordSource

	mu sync.Mutex // guards the known hosts file
}

var _ connector.Connector = (*Connector)(nil)

// New returns a Connector.
func New(cfg Config) (*Connector, error) {
	if cfg.KnownHostsPath == "" {
		return nil, errors.New("ssh connector: known hosts path is required")
	}
	c := &Connector{
		knownHosts: cfg.KnownHostsPath,
		acceptNew:  cfg.AcceptNewHostKey,
		secrets:    cfg.Secrets,
		lookupEnv:  cfg.LookupEnv,
		passwords:  cfg.Passwords,
	}
	if c.secrets == nil {
		c.secrets = noSecretProvider{}
	}
	if c.lookupEnv == nil {
		c.lookupEnv = os.LookupEnv
	}
	return c, nil
}

// Open connects to the target, through its proxy command or jump hosts
// if it has any, checks every host key on the way against the known hosts
// file and authenticates with the target's credential and identities. The
// pass timeout starts now; once it runs out the connection is closed.
func (c *Connector) Open(ctx context.Context, t connector.Target) (connector.Session, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	cred, err := connector.ParseCredential(t.Credential)
	if err != nil {
		return nil, err
	}
	timeouts := t.Timeouts.WithDefaults()
	eps, err := endpoints(t, cred, timeouts)
	if err != nil {
		return nil, err
	}
	last := &eps[len(eps)-1]
	// The passwords whose source is slow to read are fetched now, all of a
	// target's in one go, before the time limits of the connection start.
	loginPre, sudoPre := c.prefetch(ctx, t)
	if t.Password != "" {
		ref, _ := connector.ParseSecretRef(t.Password) // checked by Validate
		last.password = &passwordAuth{source: c.passwords, ctx: ctx, req: connector.PasswordRequest{
			Ref: ref, Purpose: connector.PurposeLogin, Dir: t.ReferenceDir, Target: t.Name, User: t.Login(), Address: t.Address()}}
		defer last.password.wipe()
		if loginPre != nil {
			last.password.preload(*loginPre)
		}
		if err := last.password.prefetch(); err != nil {
			wipeResult(sudoPre)
			return nil, &connector.CredentialError{Credential: cred, Reason: "get the login password", Err: err}
		}
	}
	sudo, err := c.newSudoPassword(ctx, t, sudoPre)
	if err != nil {
		return nil, err
	}
	passDeadline := time.Now().Add(timeouts.Pass)
	ctx, cancelPass := connector.WithDeadline(ctx, connector.PhasePass, passDeadline, timeouts.Pass)
	defer cancelPass()

	r, check, err := c.connect(ctx, eps)
	if err != nil {
		sudo.wipe()
		return nil, err
	}
	s := &session{
		client:        r.final(),
		route:         r,
		address:       t.Address(),
		user:          t.Login(),
		hostKey:       check.presented,
		timeouts:      timeouts,
		passDeadline:  passDeadline,
		sudoPassword:  sudo,
		loginPassword: last.password != nil && last.password.wasUsed(),
	}
	s.hostKey.NewlyPinned = check.pinned
	s.passTimer = time.AfterFunc(time.Until(passDeadline), func() { _ = r.Close() })
	return s, nil
}

// dial opens the TCP connection. A failure is unreachable, unless ctx ended,
// which is a timeout or the caller's cancellation.
func dial(ctx context.Context, address string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, &connector.UnreachableError{Address: address, Err: err}
	}
	return conn, nil
}

func classifyHandshakeError(ctx context.Context, err error, check *hostKeyCheck, address string, plan *authPlan) error {
	if check.err != nil {
		return check.err
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if pw := plan.password; pw != nil {
		pw.mu.Lock()
		perr := pw.err
		pw.mu.Unlock()
		if perr != nil {
			// The password could not be had: a credential problem, not
			// the server's.
			return &connector.CredentialError{Credential: plan.cred, Reason: "get the login password", Err: perr}
		}
	}
	if err == nil {
		return fmt.Errorf("handshake with %s: interrupted", address)
	}
	// x/crypto reports exhausted authentication only as text.
	if strings.Contains(err.Error(), "unable to authenticate") || errors.Is(err, errKeyboardRefused) {
		return plan.authError(address, err)
	}
	if check.presented.Fingerprint == "" {
		// The connection broke before the host key was seen: no SSH
		// server answered properly.
		return &connector.UnreachableError{Address: address, Err: err}
	}
	return fmt.Errorf("handshake with %s: %w", address, err)
}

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

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// longAgo is a deadline in the past: setting it on a connection makes
// blocked reads and writes return at once.
var longAgo = time.Unix(1, 0)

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
}

// Connector opens SSH sessions. Use one Connector per known hosts file in
// a process: it serialises the file's reads and writes. Its methods are
// safe for concurrent use.
type Connector struct {
	knownHosts string
	acceptNew  bool
	secrets    SecretResolver
	lookupEnv  func(string) (string, bool)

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
	}
	if c.secrets == nil {
		c.secrets = noSecretProvider{}
	}
	if c.lookupEnv == nil {
		c.lookupEnv = os.LookupEnv
	}
	return c, nil
}

// Open connects to the target, checks its host key against the known hosts
// file and authenticates with the target's credential. The pass timeout
// starts now; once it runs out the connection is closed.
func (c *Connector) Open(ctx context.Context, t connector.Target) (connector.Session, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	cred, err := connector.ParseCredential(t.Credential)
	if err != nil {
		return nil, err
	}
	timeouts := t.Timeouts.WithDefaults()
	address := t.Address()
	passDeadline := time.Now().Add(timeouts.Pass)

	ctx, cancelPass := connector.WithDeadline(ctx, connector.PhasePass, passDeadline, timeouts.Pass)
	defer cancelPass()
	ctx, cancel := connector.WithTimeout(ctx, connector.PhaseConnect, timeouts.Connect)
	defer cancel()

	auth, release, err := c.authMethod(ctx, cred)
	if err != nil {
		return nil, err
	}
	defer release()

	pinned, err := c.pinnedKeys(address)
	if err != nil {
		return nil, err
	}
	check := &hostKeyCheck{c: c, address: address}
	cfg := &gossh.ClientConfig{
		User:              t.Login(),
		Auth:              []gossh.AuthMethod{auth},
		HostKeyCallback:   check.callback,
		HostKeyAlgorithms: hostKeyAlgorithms(pinned),
	}

	conn, err := dial(ctx, address)
	if err != nil {
		return nil, err
	}
	// The handshake has no context of its own: a past deadline on the
	// connection interrupts it when ctx ends.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(longAgo) })
	sshConn, chans, reqs, err := gossh.NewClientConn(conn, address, cfg)
	interrupted := !stop()
	if err != nil || interrupted {
		_ = conn.Close()
		return nil, classifyHandshakeError(ctx, err, check, address, t.Login(), cred)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = sshConn.Close()
		return nil, fmt.Errorf("connect to %s: %w", address, err)
	}

	client := gossh.NewClient(sshConn, chans, reqs)
	s := &session{
		client:       client,
		address:      address,
		hostKey:      check.presented,
		timeouts:     timeouts,
		passDeadline: passDeadline,
	}
	s.hostKey.NewlyPinned = check.pinned
	s.passTimer = time.AfterFunc(time.Until(passDeadline), func() { _ = client.Close() })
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

func classifyHandshakeError(ctx context.Context, err error, check *hostKeyCheck, address, user string, cred connector.Credential) error {
	if check.err != nil {
		return check.err
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if err == nil {
		return fmt.Errorf("handshake with %s: interrupted", address)
	}
	// x/crypto reports exhausted authentication only as text.
	if strings.Contains(err.Error(), "unable to authenticate") {
		return &connector.AuthError{Address: address, User: user, Credential: cred, Err: err}
	}
	if check.presented.Fingerprint == "" {
		// The connection broke before the host key was seen: no SSH
		// server answered properly.
		return &connector.UnreachableError{Address: address, Err: err}
	}
	return fmt.Errorf("handshake with %s: %w", address, err)
}

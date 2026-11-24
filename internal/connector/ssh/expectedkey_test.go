// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// publicLine is the OpenSSH public key line of a key, with a comment.
func publicLine(s gossh.Signer) string {
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(s.PublicKey()))) + " host@example"
}

func expectingTarget(t *testing.T, srv *testServer, hostKeys ...string) connector.Target {
	t.Helper()
	tg := srv.target("file:" + writeKeyFile(t, keys().clientPEM, 0o600))
	tg.HostKeys = hostKeys
	return tg
}

// The key named by the setting is accepted on the first connection and
// pinned, without accept-new, whichever form names it.
func TestExpectedHostKeyIsPinned(t *testing.T) {
	forms := map[string]func(gossh.Signer) string{
		"public key line": publicLine,
		"fingerprint":     fingerprint,
	}
	for name, form := range forms {
		t.Run(name, func(t *testing.T) {
			srv := startServer(t, serverOptions{})
			c := newTestConnector(t, Config{})
			s, err := c.Open(context.Background(), expectingTarget(t, srv, form(keys().hostA)))
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			hk := s.HostKey()
			_ = s.Close()
			if !hk.NewlyPinned || hk.Fingerprint != fingerprint(keys().hostA) {
				t.Errorf("HostKey() = %+v, want hostA newly pinned", hk)
			}
			if got, want := readFile(t, c.knownHosts), pinLine(srv, keys().hostA); got != want {
				t.Errorf("known hosts = %q, want %q", got, want)
			}
		})
	}
}

// Several keys may be named, as a host has one per key type.
func TestSeveralExpectedHostKeys(t *testing.T) {
	srv := startServer(t, serverOptions{})
	c := newTestConnector(t, Config{})
	s, err := c.Open(context.Background(), expectingTarget(t, srv, fingerprint(keys().hostB), publicLine(keys().hostA)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Close()
}

// A key the setting does not name is refused with both fingerprints,
// before anything is pinned.
func TestUnexpectedHostKeyRefused(t *testing.T) {
	srv := startServer(t, serverOptions{})
	// accept-new does not override the setting.
	c := newTestConnector(t, Config{AcceptNewHostKey: true})
	_, err := c.Open(context.Background(), expectingTarget(t, srv, fingerprint(keys().hostB)))
	var ue *connector.UnexpectedHostKeyError
	if !errors.As(err, &ue) || !errors.Is(err, connector.ErrHostKeyUnexpected) {
		t.Fatalf("Open error = %v, want UnexpectedHostKeyError", err)
	}
	if ue.Presented.Fingerprint != fingerprint(keys().hostA) || len(ue.Pinned) != 0 {
		t.Errorf("error = %+v, want the presented key", ue)
	}
	for _, want := range []string{fingerprint(keys().hostA), fingerprint(keys().hostB)} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q does not show %s", err, want)
		}
	}
	if _, err := os.Stat(c.knownHosts); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("known hosts file was created for a refused key")
	}
}

// A pinned key the setting does not name is refused: the pin and the
// setting disagree, even though the host presents the pinned key.
func TestPinnedKeyNotExpectedRefused(t *testing.T) {
	srv := startServer(t, serverOptions{})
	path := writeKnownHosts(t, pinLine(srv, keys().hostA))
	c := newTestConnector(t, Config{KnownHostsPath: path})
	_, err := c.Open(context.Background(), expectingTarget(t, srv, fingerprint(keys().hostB)))
	var ue *connector.UnexpectedHostKeyError
	if !errors.As(err, &ue) || len(ue.Pinned) != 1 || ue.Pinned[0].Fingerprint != fingerprint(keys().hostA) {
		t.Fatalf("Open error = %v, want UnexpectedHostKeyError naming the pinned key", err)
	}
	if !strings.Contains(err.Error(), "pinned") {
		t.Errorf("message %q does not say a pinned key is the cause", err)
	}
	// The pinned key that the setting names connects.
	s, err := c.Open(context.Background(), expectingTarget(t, srv, fingerprint(keys().hostA)))
	if err != nil {
		t.Fatalf("Open with the matching setting: %v", err)
	}
	_ = s.Close()
}

// Without a setting nothing changes.
func TestNoExpectedHostKeyKeepsThePinningRules(t *testing.T) {
	srv := startServer(t, serverOptions{})
	c := newTestConnector(t, Config{})
	_, err := c.Open(context.Background(), expectingTarget(t, srv))
	if !errors.Is(err, connector.ErrHostKeyUnknown) {
		t.Fatalf("Open error = %v, want an unknown host key", err)
	}
}

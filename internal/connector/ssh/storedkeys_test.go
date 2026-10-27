// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
)

// mapSecrets is a secret provider holding values in memory.
type mapSecrets map[string][]byte

func (m mapSecrets) Secret(_ context.Context, name string) (*connector.Secret, error) {
	v, ok := m[name]
	if !ok {
		return nil, fmt.Errorf("secret://%s: %w", name, connector.ErrSecretNotFound)
	}
	return connector.NewSecret(append([]byte(nil), v...)), nil
}

func TestStoredSecrets(t *testing.T) {
	secrets := mapSecrets{
		"ssh/key":       keys().clientPEM,
		"ssh/protected": keys().clientProtPEM,
		"lab/pw":        []byte(loginPassword),
		"lab/sudo":      []byte(sudoPW),
	}
	passwords := connector.NewPasswords(nil, mapEnv(nil))
	passwords.Register(connector.SecretStored, connector.StoredPasswords(secrets))
	c := newTestConnector(t, Config{AcceptNewHostKey: true, Passwords: passwords, Secrets: StoredKeys{Provider: secrets}})

	t.Run("key", func(t *testing.T) {
		srv := startServer(t, serverOptions{})
		s, err := c.Open(t.Context(), srv.target("secret://ssh/key"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		_ = s.Close()
	})
	t.Run("passphrase-protected key", func(t *testing.T) {
		srv := startServer(t, serverOptions{})
		_, err := c.Open(t.Context(), srv.target("secret://ssh/protected"))
		if !errors.Is(err, connector.ErrCredential) || !strings.Contains(err.Error(), "agent") {
			t.Errorf("Open error = %v, want a refused passphrase-protected key", err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		srv := startServer(t, serverOptions{})
		_, err := c.Open(t.Context(), srv.target("secret://ssh/nope"))
		if !errors.Is(err, connector.ErrSecretNotFound) || !strings.Contains(err.Error(), "ssh/nope") {
			t.Errorf("Open error = %v, want the missing secret named", err)
		}
	})
	t.Run("passwords", func(t *testing.T) {
		srv := startServer(t, serverOptions{password: loginPassword, sudoPassword: sudoPW})
		tgt := srv.target("")
		tgt.Password, tgt.SudoPassword = "secret://lab/pw", "secret://lab/sudo"
		s, err := c.Open(t.Context(), tgt)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer func() { _ = s.Close() }()
		if _, err := s.Run(t.Context(), connector.Request{Script: []byte("whoami\n"), Sudo: connector.SudoRequired}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if login, sudo := s.(connector.AuthReporter).PasswordsUsed(); !login || !sudo {
			t.Errorf("passwords used = %v, %v", login, sudo)
		}
	})
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/opafra/lemano/internal/connector"
)

// startAgent serves an SSH agent holding keys on a Unix socket and
// returns the socket path.
func startAgent(t *testing.T, privateKeys ...any) string {
	t.Helper()
	keyring := agent.NewKeyring()
	for _, k := range privateKeys {
		if err := keyring.Add(agent.AddedKey{PrivateKey: k}); err != nil {
			t.Fatal(err)
		}
	}
	// Unix socket paths are limited to about 100 bytes, which a test's
	// TempDir can exceed.
	dir, err := os.MkdirTemp("", "lemano-agent")
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_ = agent.ServeAgent(keyring, c)
			}()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
		_ = os.RemoveAll(dir)
	})
	return sock
}

type staticResolver struct {
	signers []gossh.Signer
	got     []connector.Credential
}

func (r *staticResolver) Signers(_ context.Context, ref connector.Credential) ([]gossh.Signer, error) {
	r.got = append(r.got, ref)
	return r.signers, nil
}

func TestCredentials(t *testing.T) {
	srv := startServer(t, serverOptions{})
	// Values that must never appear in an error message.
	const garbageSecret = "s3cr3t-not-a-key-value"
	const envVar = "LEMANO_TEST_IDENTITY"
	const providerRef = "secret://ssh/lemano"
	forbidden := []string{"PRIVATE KEY", garbageSecret, string(keys().clientPEM[40:80])}

	tests := []struct {
		name       string
		credential string
		env        map[string]string
		secrets    SecretResolver
		skip       string
		wantErr    error
		wantInErr  string
	}{
		{name: "file", credential: "file:" + writeKeyFile(t, keys().clientPEM, 0o600)},
		{name: "file not authorised", credential: "file:" + writeKeyFile(t, keys().strangerPEM, 0o600), wantErr: connector.ErrAuth},
		{name: "file too open", credential: "file:" + writeKeyFile(t, keys().clientPEM, 0o644), wantErr: connector.ErrCredential,
			wantInErr: "too open", skip: "windows"},
		{name: "file with passphrase", credential: "file:" + writeKeyFile(t, keys().clientProtPEM, 0o600), wantErr: connector.ErrCredential,
			wantInErr: "agent"},
		{name: "file missing", credential: "file:" + filepath.Join(t.TempDir(), "absent"), wantErr: connector.ErrCredential},
		{name: "file not a key", credential: "file:" + writeKeyFile(t, []byte(garbageSecret), 0o600), wantErr: connector.ErrCredential},
		{name: "env", credential: "env:" + envVar, env: map[string]string{envVar: string(keys().clientPEM)}},
		{name: "env unset", credential: "env:" + envVar, wantErr: connector.ErrCredential, wantInErr: envVar},
		{name: "env not a key", credential: "env:" + envVar, env: map[string]string{envVar: garbageSecret},
			wantErr: connector.ErrCredential},
		{name: "secret without provider", credential: providerRef, wantErr: ErrNoSecretProvider,
			wantInErr: "no secret provider configured"},
		{name: "secret with provider", credential: providerRef, secrets: &staticResolver{signers: []gossh.Signer{keys().client}}},
		{name: "secret provider with no keys", credential: providerRef, secrets: &staticResolver{}, wantErr: connector.ErrCredential},
		{name: "agent", credential: "agent", env: map[string]string{"SSH_AUTH_SOCK": startAgent(t, keys().clientPriv)}, skip: "windows"},
		{name: "agent by default", credential: "", env: map[string]string{"SSH_AUTH_SOCK": startAgent(t, keys().clientPriv)}, skip: "windows"},
		{name: "agent without keys", credential: "agent", env: map[string]string{"SSH_AUTH_SOCK": startAgent(t)}, wantErr: connector.ErrAuth,
			skip: "windows"},
		{name: "agent not running", credential: "agent", wantErr: connector.ErrCredential, wantInErr: "SSH_AUTH_SOCK"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.skip == runtime.GOOS {
				t.Skipf("not supported on %s", runtime.GOOS)
			}
			c := newTestConnector(t, Config{AcceptNewHostKey: true, LookupEnv: mapEnv(tt.env), Secrets: tt.secrets})
			s, err := c.Open(context.Background(), srv.target(tt.credential))
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("Open: %v", err)
				}
				_ = s.Close()
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Open error = %v, want %v", err, tt.wantErr)
			}
			msg := err.Error()
			if tt.wantInErr != "" && !strings.Contains(msg, tt.wantInErr) {
				t.Errorf("message %q lacks %q", msg, tt.wantInErr)
			}
			for _, f := range forbidden {
				if strings.Contains(msg, f) {
					t.Errorf("message %q contains key or secret material", msg)
				}
			}
		})
	}
}

func TestSecretResolverGetsReference(t *testing.T) {
	srv := startServer(t, serverOptions{})
	r := &staticResolver{signers: []gossh.Signer{keys().client}}
	c := newTestConnector(t, Config{AcceptNewHostKey: true, Secrets: r})
	s, err := c.Open(context.Background(), srv.target("secret://ssh/lemano"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Close()
	want := connector.Credential{Kind: connector.CredentialSecret, Value: "ssh/lemano"}
	if len(r.got) != 1 || r.got[0] != want {
		t.Errorf("resolver got %+v, want [%+v]", r.got, want)
	}
}

func TestParseKeyWipesInput(t *testing.T) {
	b := append([]byte(nil), keys().clientPEM...)
	if _, err := parseKey(connector.Credential{Kind: connector.CredentialEnv, Value: "K"}, b); err != nil {
		t.Fatal(err)
	}
	for _, c := range b {
		if c != 0 {
			t.Fatal("key bytes left in the buffer after parsing")
		}
	}
}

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
	"path/filepath"
	"runtime"
	"strings"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/opafra/lemano/internal/connector"
)

// maxKeyFileSize bounds how much of a key file is read. The largest
// OpenSSH private keys (RSA 16384) are about 13 KiB.
const maxKeyFileSize = 64 << 10

// ErrNoSecretProvider is returned for secret:// credentials when no
// secret provider is configured.
var ErrNoSecretProvider = errors.New("no secret provider configured")

// SecretResolver turns a secret:// credential into signers. A provider may
// return a plain key or a short-lived certificate.
type SecretResolver interface {
	// Signers returns the signers for the reference.
	Signers(ctx context.Context, ref connector.Credential) ([]gossh.Signer, error)
}

// noSecretProvider is the resolver used until a provider is configured.
type noSecretProvider struct{}

func (noSecretProvider) Signers(context.Context, connector.Credential) ([]gossh.Signer, error) {
	return nil, ErrNoSecretProvider
}

// authMethod resolves a credential into an SSH authentication method. The
// returned cleanup releases what the method holds open (the agent
// connection) and must be called once the handshake is over.
func (c *Connector) authMethod(ctx context.Context, cred connector.Credential) (gossh.AuthMethod, func(), error) {
	noop := func() {}
	switch cred.Kind {
	case connector.CredentialAgent:
		return c.agentAuth(ctx, cred)
	case connector.CredentialFile:
		signer, err := signerFromFile(cred)
		if err != nil {
			return nil, noop, err
		}
		return gossh.PublicKeys(signer), noop, nil
	case connector.CredentialEnv:
		v, ok := c.lookupEnv(cred.Value)
		if !ok || v == "" {
			return nil, noop, &connector.CredentialError{Credential: cred, Reason: "environment variable is not set"}
		}
		signer, err := parseKey(cred, []byte(v))
		if err != nil {
			return nil, noop, err
		}
		return gossh.PublicKeys(signer), noop, nil
	case connector.CredentialSecret:
		signers, err := c.secrets.Signers(ctx, cred)
		if err != nil {
			return nil, noop, &connector.CredentialError{Credential: cred, Reason: "resolve secret", Err: err}
		}
		if len(signers) == 0 {
			return nil, noop, &connector.CredentialError{Credential: cred, Reason: "secret provider returned no keys"}
		}
		return gossh.PublicKeys(signers...), noop, nil
	default:
		return nil, noop, &connector.CredentialError{Credential: cred, Reason: "unsupported credential kind"}
	}
}

func (c *Connector) agentAuth(ctx context.Context, cred connector.Credential) (gossh.AuthMethod, func(), error) {
	sock, ok := c.lookupEnv("SSH_AUTH_SOCK")
	if !ok || sock == "" {
		return nil, func() {}, &connector.CredentialError{Credential: cred, Reason: "SSH_AUTH_SOCK is not set"}
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", sock)
	if err != nil {
		return nil, func() {}, &connector.CredentialError{Credential: cred, Reason: "connect to the SSH agent", Err: err}
	}
	// The agent is local; its deadline only guards against a hung agent
	// holding the handshake past the connect timeout.
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}
	client := agent.NewClient(conn)
	return gossh.PublicKeysCallback(client.Signers), func() { _ = conn.Close() }, nil
}

func signerFromFile(cred connector.Credential) (gossh.Signer, error) {
	path, err := expandHome(cred.Value)
	if err != nil {
		return nil, &connector.CredentialError{Credential: cred, Reason: "resolve path", Err: err}
	}
	// The path comes from the operator's own target file.
	f, err := os.Open(path) //nolint:gosec // reading the operator's chosen key file is the point
	if err != nil {
		return nil, &connector.CredentialError{Credential: cred, Reason: "open key file", Err: err}
	}
	defer func() { _ = f.Close() }() // read only: a close error loses nothing
	fi, err := f.Stat()
	if err != nil {
		return nil, &connector.CredentialError{Credential: cred, Reason: "stat key file", Err: err}
	}
	// OpenSSH refuses private keys that others can read; so does Lemano.
	// Windows has no Unix permission bits to check.
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return nil, &connector.CredentialError{Credential: cred,
			Reason: fmt.Sprintf("key file permissions %04o are too open; it must not be accessible by group or others", fi.Mode().Perm())}
	}
	b, err := io.ReadAll(io.LimitReader(f, maxKeyFileSize+1))
	if err != nil {
		return nil, &connector.CredentialError{Credential: cred, Reason: "read key file", Err: err}
	}
	if len(b) > maxKeyFileSize {
		clear(b)
		return nil, &connector.CredentialError{Credential: cred, Reason: "key file is too large to be a private key"}
	}
	return parseKey(cred, b)
}

// parseKey parses a private key and wipes the input buffer. The parse
// errors of x/crypto name formats, never key bytes.
func parseKey(cred connector.Credential, pemBytes []byte) (gossh.Signer, error) {
	defer clear(pemBytes)
	signer, err := gossh.ParsePrivateKey(pemBytes)
	if err != nil {
		var missing *gossh.PassphraseMissingError
		if errors.As(err, &missing) {
			return nil, &connector.CredentialError{Credential: cred,
				Reason: "the key is passphrase-protected; load it into the SSH agent and use the agent credential"}
		}
		return nil, &connector.CredentialError{Credential: cred, Reason: "not a usable private key", Err: err}
	}
	return signer, nil
}

func expandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
}

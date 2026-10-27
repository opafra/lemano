// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	gossh "golang.org/x/crypto/ssh"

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

// credentialSigners resolves a credential that names a key (file:, env:
// or secret://) into signers. The agent is handled with the identities.
func (c *Connector) credentialSigners(ctx context.Context, cred connector.Credential) ([]gossh.Signer, error) {
	switch cred.Kind {
	case connector.CredentialFile:
		signer, err := signerFromFile(cred)
		if err != nil {
			return nil, err
		}
		return []gossh.Signer{signer}, nil
	case connector.CredentialEnv:
		v, ok := c.lookupEnv(cred.Value)
		if !ok || v == "" {
			return nil, &connector.CredentialError{Credential: cred, Reason: "environment variable is not set"}
		}
		signer, err := parseKey(cred, []byte(v))
		if err != nil {
			return nil, err
		}
		return []gossh.Signer{signer}, nil
	case connector.CredentialSecret:
		signers, err := c.secrets.Signers(ctx, cred)
		if err != nil {
			return nil, &connector.CredentialError{Credential: cred, Reason: "resolve secret", Err: err}
		}
		if len(signers) == 0 {
			return nil, &connector.CredentialError{Credential: cred, Reason: "secret provider returned no keys"}
		}
		return signers, nil
	default:
		return nil, &connector.CredentialError{Credential: cred, Reason: "unsupported credential kind"}
	}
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

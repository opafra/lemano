// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// StoredKeys is the SecretResolver of private keys kept in a secret
// store: a credential secret://<name> names the secret that holds the
// key.
type StoredKeys struct {
	Provider connector.SecretProvider
}

// Signers reads the key and parses it; the value is wiped after. A key
// with a passphrase is refused: such keys are used through the SSH agent
// only, and Lemano never asks for a passphrase.
func (k StoredKeys) Signers(ctx context.Context, ref connector.Credential) ([]gossh.Signer, error) {
	if k.Provider == nil {
		return nil, ErrNoSecretProvider
	}
	s, err := k.Provider.Secret(ctx, ref.Value)
	if err != nil {
		return nil, err
	}
	defer s.Wipe()
	signer, err := gossh.ParsePrivateKey(s.Bytes())
	if err != nil {
		var missing *gossh.PassphraseMissingError
		if errors.As(err, &missing) {
			return nil, errors.New("the stored key is passphrase-protected; keys with a passphrase are used through the SSH agent only")
		}
		return nil, errors.New("the stored secret is not a usable private key")
	}
	return []gossh.Signer{signer}, nil
}

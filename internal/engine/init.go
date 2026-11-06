// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/store"
)

// KeyOptions says where the provider key that seals the store comes from:
// a passphrase when one is given, else the key file.
type KeyOptions struct {
	// KeyPath is the key file.
	KeyPath string
	// Passphrase, if not empty, is used instead of the key file. It is at
	// least 16 characters long.
	Passphrase string
}

// provider returns the key provider the options name.
func (o KeyOptions) provider() (crypto.KeyProvider, error) {
	if o.Passphrase != "" {
		p, err := crypto.NewPassphraseProvider(o.Passphrase)
		if err != nil {
			return nil, err
		}
		return p, nil
	}
	if o.KeyPath == "" {
		return nil, errors.New("no key file path")
	}
	return crypto.KeyFileProvider{Path: o.KeyPath}, nil
}

// Init creates a store at storePath, sealed by the key the options name.
// Without a passphrase it uses the key file, creating it first if it does
// not exist; an existing key file is never overwritten. It refuses to
// replace an existing store.
func Init(ctx context.Context, storePath string, keys KeyOptions) (*v1alpha1.InitResponse, error) {
	if _, err := os.Lstat(storePath); err == nil {
		return nil, fmt.Errorf("create store %s: %w", storePath, store.ErrStoreExists)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("create store: %w", err)
	}
	resp := &v1alpha1.InitResponse{StorePath: storePath}
	if keys.Passphrase == "" {
		resp.KeyPath = keys.KeyPath
		err := crypto.GenerateKeyFile(ctx, keys.KeyPath)
		switch {
		case err == nil:
			resp.KeyCreated = true
		case errors.Is(err, crypto.ErrKeyFileExists):
			// One key can seal several stores; it is used, never replaced.
		default:
			return nil, err
		}
	}
	provider, err := keys.provider()
	var s *store.Store
	if err == nil {
		s, err = store.Create(ctx, storePath, store.Keys{Provider: provider})
	}
	if err != nil {
		// store.Create leaves nothing behind when it fails: a key file
		// that seals nothing would only mislead.
		if resp.KeyCreated {
			_ = os.Remove(keys.KeyPath)
		}
		return nil, err
	}
	// The store exists and is sealed by the key from here on: the key is
	// kept even when closing fails, or the store could never be opened.
	if err := s.Close(); err != nil {
		return nil, fmt.Errorf("close the new store %s: %w", storePath, err)
	}
	return resp, nil
}

// OpenStore opens the store at path with the key the options name.
func OpenStore(ctx context.Context, path string, keys KeyOptions) (*store.Store, error) {
	provider, err := keys.provider()
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, path, store.Keys{Provider: provider})
}

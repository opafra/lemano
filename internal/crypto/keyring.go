// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// KeyProvider supplies the provider key that seals a store's keys.
//
// meta is the metadata the provider returned when the store keys were
// sealed, or nil when sealing them for the first time under this provider.
// Provide returns a fresh 32-byte key and the metadata to keep with the
// sealed store keys. For the same metadata and the same configuration a
// provider must return the same key. Metadata is never secret: a provider
// that needs a secret keeps only a reference to it, or a form of it sealed
// by an outside key service.
//
// The keyring clears the returned key once it has used it, so a provider
// must not keep or share that slice.
type KeyProvider interface {
	Provide(ctx context.Context, meta []byte) (key, newMeta []byte, err error)
}

// Keyring seals and opens blobs and computes keyed hashes with a store's
// keys: a hash key and one or more wrapping keys, all random. The store
// keys are kept sealed under a provider key; Sealed returns that form for
// the caller to persist. A Keyring never changes once built: the methods
// that rotate keys return a new Keyring. It is safe for concurrent use.
type Keyring struct {
	keys     storeKeys
	sealKey  []byte
	meta     []byte
	sealed   []byte
	resealed bool
}

// NewKeyring creates a store's keys from crypto/rand and seals them under
// the provider's key. It is called once, when the store is created.
func NewKeyring(ctx context.Context, provider KeyProvider) (*Keyring, error) {
	hash, err := randomBytes(KeySize)
	if err != nil {
		return nil, fmt.Errorf("create store keys: %w", err)
	}
	wrap, err := randomBytes(KeySize)
	if err != nil {
		return nil, fmt.Errorf("create store keys: %w", err)
	}
	wk, err := newWrapKey(wrap)
	if err != nil {
		return nil, fmt.Errorf("create store keys: %w", err)
	}
	return sealUnder(ctx, provider, storeKeys{hash: hash, wrap: []*wrapKey{wk}})
}

// OpenKeyring opens store keys sealed by NewKeyring or one of the rotation
// methods. It tries the primary provider first. If that fails and fallback
// is not nil, it tries the fallback, and on success seals the store keys
// again under the primary; Resealed then reports true and the caller must
// persist Sealed. This is how a key file or passphrase is replaced by
// configuration.
func OpenKeyring(ctx context.Context, sealed []byte, primary, fallback KeyProvider) (*Keyring, error) {
	s, err := parseStoreKeys(sealed)
	if err != nil {
		return nil, fmt.Errorf("open store keys: %w", err)
	}
	r, primaryErr := openWith(ctx, primary, s)
	if primaryErr == nil {
		r.sealed = append([]byte(nil), sealed...)
		return r, nil
	}
	if fallback == nil || ctx.Err() != nil {
		return nil, fmt.Errorf("open store keys: %w", primaryErr)
	}
	old, fallbackErr := openWith(ctx, fallback, s)
	if fallbackErr != nil {
		return nil, fmt.Errorf("open store keys: primary key: %w; fallback key: %w", primaryErr, fallbackErr)
	}
	r, err = sealUnder(ctx, primary, old.keys)
	if err != nil {
		return nil, fmt.Errorf("seal store keys under the primary key: %w", err)
	}
	r.resealed = true
	return r, nil
}

func openWith(ctx context.Context, provider KeyProvider, s sealedStoreKeys) (*Keyring, error) {
	if provider == nil {
		return nil, errors.New("no key provider configured")
	}
	providerKey, meta, err := provider.Provide(ctx, append([]byte(nil), s.meta...))
	if err != nil {
		return nil, err
	}
	defer clear(providerKey)
	sealKey, err := sealingKey(providerKey)
	if err != nil {
		return nil, err
	}
	keys, err := openStoreKeys(sealKey, s)
	if err != nil {
		return nil, err
	}
	return &Keyring{keys: keys, sealKey: sealKey, meta: meta}, nil
}

// sealUnder asks the provider for a key with fresh metadata and seals keys
// under it.
func sealUnder(ctx context.Context, provider KeyProvider, keys storeKeys) (*Keyring, error) {
	if provider == nil {
		return nil, errors.New("no key provider configured")
	}
	providerKey, meta, err := provider.Provide(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer clear(providerKey)
	sealKey, err := sealingKey(providerKey)
	if err != nil {
		return nil, err
	}
	return seal(keys, sealKey, meta)
}

func seal(keys storeKeys, sealKey, meta []byte) (*Keyring, error) {
	sealed, err := sealStoreKeys(sealKey, meta, keys)
	if err != nil {
		return nil, fmt.Errorf("seal store keys: %w", err)
	}
	return &Keyring{keys: keys, sealKey: sealKey, meta: meta, sealed: sealed}, nil
}

// Reseal returns a keyring with the same store keys sealed under another
// provider's key, for a new passphrase or key file. Blobs and keyed hashes
// are untouched: only the small sealed store keys change. The caller
// persists the new keyring's Sealed in place of the old.
func (r *Keyring) Reseal(ctx context.Context, provider KeyProvider) (*Keyring, error) {
	nr, err := sealUnder(ctx, provider, r.keys)
	if err != nil {
		return nil, fmt.Errorf("reseal store keys: %w", err)
	}
	return nr, nil
}

// RotateWrappingKey returns a keyring with a new random wrapping key, used
// for every blob sealed from now on. The previous wrapping keys stay so
// that existing blobs still open, until Rewrap has moved them all and
// RetireWrappingKeys drops the old keys. The hash key does not change, so
// keyed hashes stay the same. The caller persists the new Sealed.
func (r *Keyring) RotateWrappingKey() (*Keyring, error) {
	if len(r.keys.wrap) >= maxWrapKeys {
		return nil, fmt.Errorf("rotate wrapping key: already %d wrapping keys; rewrap blobs and retire old keys first", maxWrapKeys)
	}
	key, err := randomBytes(KeySize)
	if err != nil {
		return nil, fmt.Errorf("rotate wrapping key: %w", err)
	}
	wk, err := newWrapKey(key)
	if err != nil {
		return nil, fmt.Errorf("rotate wrapping key: %w", err)
	}
	keys := storeKeys{hash: r.keys.hash, wrap: append([]*wrapKey{wk}, r.keys.wrap...)}
	return seal(keys, r.sealKey, r.meta)
}

// RetireWrappingKeys returns a keyring that keeps only the current
// wrapping key. Blobs still sealed under a retired key no longer open, so
// the caller first rewraps every blob. The caller persists the new Sealed.
func (r *Keyring) RetireWrappingKeys() (*Keyring, error) {
	keys := storeKeys{hash: r.keys.hash, wrap: r.keys.wrap[:1:1]}
	return seal(keys, r.sealKey, r.meta)
}

// Sealed returns the store keys sealed under the provider key, with the
// provider's metadata. The caller persists it and passes it to OpenKeyring.
// It holds no secret in the clear.
func (r *Keyring) Sealed() []byte {
	return append([]byte(nil), r.sealed...)
}

// Resealed reports whether OpenKeyring opened the store keys through the
// fallback provider and sealed them again under the primary, in which case
// the caller must persist Sealed.
func (r *Keyring) Resealed() bool {
	return r.resealed
}

// KeyID returns the current wrapping key's ID in hexadecimal. It names the
// key in sealed blobs without revealing it.
func (r *Keyring) KeyID() string {
	return hex.EncodeToString(r.keys.wrap[0].id[:])
}

// Hash returns the keyed hash of data under the store's hash key.
func (r *Keyring) Hash(data []byte) KeyedHash {
	return keyedHash(r.keys.hash, data)
}

// Format keeps the keys out of every fmt verb, including %#v and %x, which
// would otherwise print the unexported fields.
func (r Keyring) Format(f fmt.State, _ rune) {
	s := "crypto.Keyring{}"
	if len(r.keys.wrap) > 0 {
		s = "crypto.Keyring{keyID: " + r.KeyID() + "}"
	}
	// fmt.State has no way to report a write error back to the caller.
	_, _ = io.WriteString(f, s)
}

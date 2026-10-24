// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"crypto/hkdf"
	"crypto/sha256"
	"fmt"
	"io"
)

// KeySize is the size in bytes of provider keys, store keys and data keys.
const KeySize = 32

const keyIDSize = 8

// HKDF info labels. HKDF is used only where a value must be tied to a key
// without exposing it: the key that seals the store keys is derived from
// the provider key, so the provider key itself encrypts nothing, and a
// wrapping key's ID is derived from that wrapping key. The store keys are
// random and never derived.
const (
	labelStoreKeySealing = "lemano v1 store key sealing"
	labelKeyID           = "lemano v1 key id"
)

// wrapKey is a store wrapping key and the ID that names it in sealed blobs.
type wrapKey struct {
	id  [keyIDSize]byte
	key []byte
}

func newWrapKey(key []byte) (*wrapKey, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: wrapping key is %d bytes, want %d", ErrInvalidKey, len(key), KeySize)
	}
	id, err := deriveKey(key, labelKeyID, keyIDSize)
	if err != nil {
		return nil, err
	}
	wk := &wrapKey{key: key}
	copy(wk.id[:], id)
	return wk, nil
}

// deriveKey is HKDF-SHA-256 without a salt, which RFC 5869 allows when the
// input is already a uniformly random key.
func deriveKey(secret []byte, info string, n int) ([]byte, error) {
	k, err := hkdf.Key(sha256.New, secret, nil, info, n)
	if err != nil {
		return nil, fmt.Errorf("derive key: %w", err)
	}
	return k, nil
}

// Format keeps the key out of every fmt verb, including %#v and %x, which
// would otherwise print the unexported fields.
func (wk wrapKey) Format(f fmt.State, _ rune) {
	// fmt.State has no way to report a write error back to the caller.
	_, _ = io.WriteString(f, "crypto.wrapKey{redacted}")
}

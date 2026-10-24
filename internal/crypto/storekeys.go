// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"encoding/binary"
	"fmt"
)

// Sealed store keys, format version 1. All sizes are in bytes.
//
//	offset  size           field
//	0       1              format version, 0x01
//	1       2              length L of the provider metadata, big-endian
//	3       L              provider metadata, as returned by the key provider
//	3+L     12             random nonce
//	15+L    32+32*n+16     store keys sealed with AES-256-GCM: the hash key, then
//	                       n wrapping keys (1 to 16), current first, then the tag
//
// The sealing key is HKDF-SHA-256 of the provider key under the label
// "lemano v1 store key sealing". The additional authenticated data is
// bytes 0 to 2+L, so the provider metadata cannot be swapped either.
const (
	storeKeysVersion1 = 0x01

	maxProviderMetaSize = 4096
	maxWrapKeys         = 16
	minStoreKeysSize    = 3 + nonceSize + KeySize + KeySize + tagSize
)

// storeKeys is the plaintext held inside sealed store keys.
type storeKeys struct {
	hash []byte
	wrap []*wrapKey // current first
}

// sealedStoreKeys points into the bytes of sealed store keys.
type sealedStoreKeys struct {
	header []byte // version, length and metadata: the AAD
	meta   []byte
	nonce  []byte
	sealed []byte
}

func parseStoreKeys(b []byte) (sealedStoreKeys, error) {
	var s sealedStoreKeys
	if len(b) == 0 {
		return s, ErrTruncated
	}
	if b[0] != storeKeysVersion1 {
		return s, fmt.Errorf("%w: %d", ErrUnsupportedVersion, b[0])
	}
	if len(b) < minStoreKeysSize {
		return s, ErrTruncated
	}
	metaLen := int(binary.BigEndian.Uint16(b[1:3]))
	if metaLen > maxProviderMetaSize {
		return s, fmt.Errorf("%w: provider metadata of %d bytes exceeds %d", ErrMalformed, metaLen, maxProviderMetaSize)
	}
	if len(b) < minStoreKeysSize+metaLen {
		return s, ErrTruncated
	}
	keysLen := len(b) - 3 - metaLen - nonceSize - tagSize
	n := keysLen/KeySize - 1
	if keysLen%KeySize != 0 || n < 1 || n > maxWrapKeys {
		return s, fmt.Errorf("%w: sealed store keys have an invalid length", ErrMalformed)
	}
	s.header = b[:3+metaLen]
	s.meta = b[3 : 3+metaLen]
	s.nonce = b[3+metaLen : 3+metaLen+nonceSize]
	s.sealed = b[3+metaLen+nonceSize:]
	return s, nil
}

// sealStoreKeys seals keys under sealKey with the provider's metadata.
func sealStoreKeys(sealKey, meta []byte, keys storeKeys) ([]byte, error) {
	if len(meta) > maxProviderMetaSize {
		return nil, fmt.Errorf("%w: provider metadata of %d bytes exceeds %d", ErrInvalidMetadata, len(meta), maxProviderMetaSize)
	}
	if len(keys.wrap) < 1 || len(keys.wrap) > maxWrapKeys {
		return nil, fmt.Errorf("%d wrapping keys, want 1 to %d", len(keys.wrap), maxWrapKeys)
	}
	nonce, err := randomBytes(nonceSize)
	if err != nil {
		return nil, err
	}
	aead, err := newGCM(sealKey)
	if err != nil {
		return nil, err
	}
	plaintext := make([]byte, 0, KeySize*(1+len(keys.wrap)))
	plaintext = append(plaintext, keys.hash...)
	for _, wk := range keys.wrap {
		plaintext = append(plaintext, wk.key...)
	}
	defer clear(plaintext)

	out := make([]byte, 0, 3+len(meta)+nonceSize+len(plaintext)+tagSize)
	out = append(out, storeKeysVersion1)
	out = binary.BigEndian.AppendUint16(out, uint16(len(meta))) //nolint:gosec // len(meta) is at most maxProviderMetaSize
	out = append(out, meta...)
	aad := append([]byte(nil), out...)
	out = append(out, nonce...)
	return aead.Seal(out, nonce, plaintext, aad), nil
}

// openStoreKeys authenticates and decrypts sealed store keys. A wrong
// sealing key and altered data look the same to AES-GCM; both give
// ErrWrongKey, since the wrong key is by far the likelier cause.
func openStoreKeys(sealKey []byte, s sealedStoreKeys) (storeKeys, error) {
	var keys storeKeys
	aead, err := newGCM(sealKey)
	if err != nil {
		return keys, err
	}
	plaintext, err := aead.Open(nil, s.nonce, s.sealed, s.header)
	if err != nil {
		return keys, ErrWrongKey
	}
	keys.hash = plaintext[:KeySize]
	for off := KeySize; off < len(plaintext); off += KeySize {
		wk, err := newWrapKey(plaintext[off : off+KeySize])
		if err != nil {
			return storeKeys{}, err
		}
		keys.wrap = append(keys.wrap, wk)
	}
	return keys, nil
}

// sealingKey derives the key that seals the store keys from a provider key.
func sealingKey(providerKey []byte) ([]byte, error) {
	if len(providerKey) != KeySize {
		return nil, fmt.Errorf("%w: provider key is %d bytes, want %d", ErrInvalidKey, len(providerKey), KeySize)
	}
	return deriveKey(providerKey, labelStoreKeySealing, KeySize)
}

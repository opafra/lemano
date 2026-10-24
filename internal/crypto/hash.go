// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

const keyedHashPrefix = "hmac-sha256:"

// KeyedHash is an HMAC-SHA-256 of some content under a keyring's hash key.
// It identifies a blob and replaces a plain content hash in records. It is
// not secret.
type KeyedHash [sha256.Size]byte

// String returns the hash as "hmac-sha256:" followed by 64 lowercase
// hexadecimal digits.
func (h KeyedHash) String() string {
	return keyedHashPrefix + hex.EncodeToString(h[:])
}

// Equal reports whether two keyed hashes are the same, in constant time.
func (h KeyedHash) Equal(other KeyedHash) bool {
	return hmac.Equal(h[:], other[:])
}

// MarshalText implements encoding.TextMarshaler, so a keyed hash appears in
// JSON in its string form.
func (h KeyedHash) MarshalText() ([]byte, error) {
	return []byte(h.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (h *KeyedHash) UnmarshalText(text []byte) error {
	parsed, err := ParseKeyedHash(string(text))
	if err != nil {
		return err
	}
	*h = parsed
	return nil
}

// ParseKeyedHash parses the string form written by KeyedHash.String. Only
// lowercase hexadecimal is accepted, so each hash has a single spelling and
// records that hold it canonicalise to the same bytes.
func ParseKeyedHash(s string) (KeyedHash, error) {
	var h KeyedHash
	digits, ok := strings.CutPrefix(s, keyedHashPrefix)
	if !ok || len(digits) != hex.EncodedLen(len(h)) {
		return h, fmt.Errorf("%w: want %s<64 lowercase hex digits>", ErrInvalidKeyedHash, keyedHashPrefix)
	}
	for _, c := range digits {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return h, fmt.Errorf("%w: want %s<64 lowercase hex digits>", ErrInvalidKeyedHash, keyedHashPrefix)
		}
	}
	if _, err := hex.Decode(h[:], []byte(digits)); err != nil {
		return h, fmt.Errorf("%w: %w", ErrInvalidKeyedHash, err)
	}
	return h, nil
}

func keyedHash(key, data []byte) KeyedHash {
	mac := hmac.New(sha256.New, key)
	// hash.Hash.Write never returns an error.
	mac.Write(data)
	var h KeyedHash
	mac.Sum(h[:0])
	return h
}

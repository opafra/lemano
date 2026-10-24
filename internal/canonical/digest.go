// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// digestPrefix names the hash function in the written form, so a later
// change of function does not make old and new values ambiguous.
const digestPrefix = "sha256:"

// Digest is a SHA-256 hash. It is written sha256:<64 lowercase hex digits>
// in records, in JSON and on the command line, and is comparable, so it can
// be a map key. The zero Digest is not the hash of any input anyone can
// produce, so [Digest.IsZero] tells an unset field from a real hash.
type Digest [sha256.Size]byte

// Sum returns the SHA-256 hash of canonical, which should be the output of
// [Transform] or [Marshal]. Hashing anything else gives a value that
// another implementation cannot reproduce.
func Sum(canonical []byte) Digest {
	return sha256.Sum256(canonical)
}

// ParseDigest parses the written form of a digest. It accepts exactly what
// [Digest.String] produces: lowercase hex, no spaces, nothing around it.
// The error wraps [ErrInvalidDigest] and does not quote s.
func ParseDigest(s string) (Digest, error) {
	var d Digest
	if len(s) < len(digestPrefix) || s[:len(digestPrefix)] != digestPrefix {
		return d, fmt.Errorf("%w: want the prefix %q", ErrInvalidDigest, digestPrefix)
	}
	hexPart := s[len(digestPrefix):]
	if len(hexPart) != 2*sha256.Size {
		return d, fmt.Errorf("%w: want %d hex digits, got %d bytes", ErrInvalidDigest, 2*sha256.Size, len(hexPart))
	}
	for i := 0; i < len(hexPart); i++ {
		if c := hexPart[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return d, fmt.Errorf("%w: want lowercase hex digits", ErrInvalidDigest)
		}
	}
	// The characters are checked, so Decode cannot fail.
	if _, err := hex.Decode(d[:], []byte(hexPart)); err != nil {
		return Digest{}, fmt.Errorf("%w: %w", ErrInvalidDigest, err)
	}
	return d, nil
}

// String returns the written form, sha256:<64 lowercase hex digits>.
func (d Digest) String() string {
	return digestPrefix + hex.EncodeToString(d[:])
}

// IsZero reports whether d is the zero Digest, which stands for a field
// that was never set.
func (d Digest) IsZero() bool {
	return d == Digest{}
}

// MarshalText implements encoding.TextMarshaler, so a Digest is a JSON
// string and can be a JSON object key.
func (d Digest) MarshalText() ([]byte, error) {
	return []byte(d.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler with the strictness of
// [ParseDigest].
func (d *Digest) UnmarshalText(text []byte) error {
	parsed, err := ParseDigest(string(text))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

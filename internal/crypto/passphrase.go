// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/sha512"
	"encoding/json"
	"fmt"
	"io"
	"unicode/utf8"
)

// Passphrase parameters for PBKDF2: a work factor that makes each guess
// costly, and a salt that defeats precomputed tables.
const (
	// MinPassphraseLength is the shortest passphrase accepted, in
	// characters (Unicode code points).
	MinPassphraseLength = 16
	// PBKDF2Iterations is the PBKDF2-HMAC-SHA-512 iteration count used for
	// new metadata and the lowest count accepted from stored metadata.
	PBKDF2Iterations = 600_000
	// PBKDF2SaltSize is the size in bytes of the random salt.
	PBKDF2SaltSize = 32
)

const (
	kdfPBKDF2SHA512 = "pbkdf2-sha512"
	// maxPBKDF2Iterations bounds the work that altered metadata can force
	// on every start.
	maxPBKDF2Iterations = 10_000_000
)

// PassphraseProvider derives the provider key from a passphrase with
// PBKDF2-HMAC-SHA-512. Its metadata records the salt and the iteration
// count; it is kept inside the sealed store keys, so the derivation runs
// once each time the store is opened, never per blob. Sealing under a new
// passphrase draws a new salt.
type PassphraseProvider struct {
	passphrase    string
	iterations    int
	minIterations int
}

// NewPassphraseProvider returns a provider for passphrase, which must have
// at least MinPassphraseLength characters.
func NewPassphraseProvider(passphrase string) (*PassphraseProvider, error) {
	if utf8.RuneCountInString(passphrase) < MinPassphraseLength {
		return nil, ErrShortPassphrase
	}
	return &PassphraseProvider{
		passphrase:    passphrase,
		iterations:    PBKDF2Iterations,
		minIterations: PBKDF2Iterations,
	}, nil
}

// passphraseMeta is the stored metadata. The salt is written in base64 by
// encoding/json.
type passphraseMeta struct {
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       []byte `json:"salt"`
}

// Provide derives the key. With no metadata it draws a new salt and
// returns metadata for it; with metadata it reuses the stored salt and
// iteration count after checking them.
func (p *PassphraseProvider) Provide(ctx context.Context, meta []byte) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var m passphraseMeta
	if len(meta) == 0 {
		salt, err := randomBytes(PBKDF2SaltSize)
		if err != nil {
			return nil, nil, err
		}
		m = passphraseMeta{KDF: kdfPBKDF2SHA512, Iterations: p.iterations, Salt: salt}
	} else {
		var err error
		if m, err = p.parseMeta(meta); err != nil {
			return nil, nil, err
		}
	}
	key, err := pbkdf2Key(p.passphrase, m.Salt, m.Iterations)
	if err != nil {
		return nil, nil, err
	}
	out, err := json.Marshal(m)
	if err != nil {
		clear(key)
		return nil, nil, fmt.Errorf("encode passphrase metadata: %w", err)
	}
	return key, out, nil
}

func (p *PassphraseProvider) parseMeta(meta []byte) (passphraseMeta, error) {
	var m passphraseMeta
	dec := json.NewDecoder(bytes.NewReader(meta))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("%w: %w", ErrInvalidMetadata, err)
	}
	if dec.More() {
		return m, fmt.Errorf("%w: trailing data", ErrInvalidMetadata)
	}
	switch {
	case m.KDF != kdfPBKDF2SHA512:
		return m, fmt.Errorf("%w: unknown kdf %q", ErrInvalidMetadata, m.KDF)
	case m.Iterations < p.minIterations || m.Iterations > maxPBKDF2Iterations:
		return m, fmt.Errorf("%w: %d iterations, want %d to %d", ErrInvalidMetadata, m.Iterations, p.minIterations, maxPBKDF2Iterations)
	case len(m.Salt) != PBKDF2SaltSize:
		return m, fmt.Errorf("%w: salt is %d bytes, want %d", ErrInvalidMetadata, len(m.Salt), PBKDF2SaltSize)
	}
	return m, nil
}

func pbkdf2Key(passphrase string, salt []byte, iterations int) ([]byte, error) {
	key, err := pbkdf2.Key(sha512.New, passphrase, salt, iterations, KeySize)
	if err != nil {
		return nil, fmt.Errorf("derive key from passphrase: %w", err)
	}
	return key, nil
}

// Format keeps the passphrase out of every fmt verb, including %#v, which
// would otherwise print the unexported fields.
func (p PassphraseProvider) Format(f fmt.State, _ rune) {
	// fmt.State has no way to report a write error back to the caller.
	_, _ = io.WriteString(f, "crypto.PassphraseProvider{redacted}")
}

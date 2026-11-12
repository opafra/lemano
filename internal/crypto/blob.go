// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
)

// Sealed blob format, version 1. All sizes are in bytes.
//
//	offset  size    field
//	0       1       format version, 0x01
//	1       8       ID of the store wrapping key that sealed the data key
//	9       12      nonce for sealing the data key
//	21      48      data key sealed with AES-256-GCM under the wrapping key (32 + 16-byte tag)
//	69      12      nonce for sealing the content
//	81      n + 16  content sealed with AES-256-GCM under the data key (n + 16-byte tag)
//
// The additional authenticated data is, for the data key, bytes 0 to 8
// (version and key ID) followed by the 32 bytes of the blob's keyed hash,
// and for the content, byte 0 followed by the keyed hash. Every byte is
// therefore authenticated: the version is checked and authenticated, the
// key ID and the data key's nonce and ciphertext by the first seal, the
// content's nonce and ciphertext by the second. The content's tag does not
// cover the key ID or the sealed data key, so Rewrap can replace them
// without touching the content.
//
// Nonces are 96 random bits. Each data key seals one message only, and the
// wrapping key seals one data key per blob, far below the bound where
// random 96-bit nonces risk a collision.
const (
	blobVersion1 = 0x01

	nonceSize      = 12
	tagSize        = 16
	sealedKeySize  = KeySize + tagSize
	offKeyID       = 1
	offKeyNonce    = offKeyID + keyIDSize
	offSealedKey   = offKeyNonce + nonceSize
	offDataNonce   = offSealedKey + sealedKeySize
	headerSize     = offDataNonce + nonceSize
	minSealedSize  = headerSize + tagSize
	maxContentSize = 1 << 30 // far above any stored file, below AES-GCM's 64 GiB per message, and fits a 32-bit int
)

// sealedBlob points into the bytes of a sealed blob.
type sealedBlob struct {
	keyID     [keyIDSize]byte
	keyNonce  []byte
	sealedKey []byte
	dataNonce []byte
	content   []byte
}

func parseSealed(b []byte) (sealedBlob, error) {
	var s sealedBlob
	if len(b) == 0 {
		return s, ErrTruncated
	}
	if b[0] != blobVersion1 {
		return s, fmt.Errorf("%w: %d", ErrUnsupportedVersion, b[0])
	}
	if len(b) < minSealedSize {
		return s, ErrTruncated
	}
	copy(s.keyID[:], b[offKeyID:offKeyNonce])
	s.keyNonce = b[offKeyNonce:offSealedKey]
	s.sealedKey = b[offSealedKey:offDataNonce]
	s.dataNonce = b[offDataNonce:headerSize]
	s.content = b[headerSize:]
	return s, nil
}

// Seal encrypts plaintext under a fresh data key wrapped by the current
// wrapping key. It returns the plaintext's keyed hash, which identifies
// the blob and must be passed to Open, and the sealed bytes.
func (r *Keyring) Seal(plaintext []byte) (KeyedHash, []byte, error) {
	id := r.Hash(plaintext)
	out, err := r.sealAs(id, plaintext)
	return id, out, err
}

// labelPrefix separates the identifiers of labelled values from the keyed
// hashes of blob contents.
const labelPrefix = "lemano.label\x00"

// labelID is the identifier a labelled value is sealed under: the keyed
// hash of its label, never of the value.
func (r *Keyring) labelID(label string) KeyedHash {
	return r.Hash([]byte(labelPrefix + label))
}

// SealLabelled encrypts plaintext as Seal does, under a fresh data key
// wrapped by the current wrapping key, but binds it to label instead of
// to the plaintext's keyed hash: the label (a secret's name, say) is
// authenticated with it, so the sealed bytes cannot be opened under
// another label, and nothing derived from the plaintext is kept.
func (r *Keyring) SealLabelled(label string, plaintext []byte) ([]byte, error) {
	return r.sealAs(r.labelID(label), plaintext)
}

// OpenLabelled authenticates and decrypts what SealLabelled sealed under
// label. Any other label fails with ErrAuthFailed.
func (r *Keyring) OpenLabelled(label string, sealed []byte) ([]byte, error) {
	return r.Open(r.labelID(label), sealed)
}

// sealAs seals plaintext with id as its additional authenticated data.
func (r *Keyring) sealAs(id KeyedHash, plaintext []byte) ([]byte, error) {
	if len(plaintext) > maxContentSize {
		return nil, fmt.Errorf("seal blob %s: content of %d bytes exceeds the limit of %d", id, len(plaintext), maxContentSize)
	}
	dataKey, err := randomBytes(KeySize)
	if err != nil {
		return nil, fmt.Errorf("seal blob %s: %w", id, err)
	}
	defer clear(dataKey)
	dataNonce, err := randomBytes(nonceSize)
	if err != nil {
		return nil, fmt.Errorf("seal blob %s: %w", id, err)
	}
	dataAEAD, err := newGCM(dataKey)
	if err != nil {
		return nil, fmt.Errorf("seal blob %s: %w", id, err)
	}

	out := make([]byte, 0, headerSize+len(plaintext)+tagSize)
	out, err = appendSealedKey(out, r.keys.wrap[0], id, dataKey)
	if err != nil {
		return nil, fmt.Errorf("seal blob %s: %w", id, err)
	}
	out = append(out, dataNonce...)
	return dataAEAD.Seal(out, dataNonce, plaintext, contentAAD(id)), nil
}

// Open authenticates and decrypts a sealed blob. id is the keyed hash
// returned by Seal; opening a blob under any other id fails with
// ErrAuthFailed. The blob is opened with the wrapping key its key ID
// names; if the keyring holds no such key, Open returns ErrWrongKey.
func (r *Keyring) Open(id KeyedHash, sealed []byte) ([]byte, error) {
	s, err := parseSealed(sealed)
	if err != nil {
		return nil, fmt.Errorf("open blob %s: %w", id, err)
	}
	dataKey, err := r.unsealKey(id, s)
	if err != nil {
		return nil, fmt.Errorf("open blob %s: %w", id, err)
	}
	defer clear(dataKey)
	plaintext, err := openContent(dataKey, id, s)
	if err != nil {
		return nil, fmt.Errorf("open blob %s: %w", id, err)
	}
	return plaintext, nil
}

// Rewrap re-seals a blob's data key under the current wrapping key,
// leaving the content's ciphertext as it is. After RotateWrappingKey it
// moves blobs off the old wrapping keys so they can be retired. The
// content is authenticated first, so a damaged blob is reported rather
// than carried over.
func (r *Keyring) Rewrap(id KeyedHash, sealed []byte) ([]byte, error) {
	s, err := parseSealed(sealed)
	if err != nil {
		return nil, fmt.Errorf("rewrap blob %s: %w", id, err)
	}
	dataKey, err := r.unsealKey(id, s)
	if err != nil {
		return nil, fmt.Errorf("rewrap blob %s: %w", id, err)
	}
	defer clear(dataKey)
	plaintext, err := openContent(dataKey, id, s)
	if err != nil {
		return nil, fmt.Errorf("rewrap blob %s: %w", id, err)
	}
	clear(plaintext)

	out := make([]byte, 0, len(sealed))
	out, err = appendSealedKey(out, r.keys.wrap[0], id, dataKey)
	if err != nil {
		return nil, fmt.Errorf("rewrap blob %s: %w", id, err)
	}
	out = append(out, s.dataNonce...)
	out = append(out, s.content...)
	return out, nil
}

// appendSealedKey appends the version, the key ID, a fresh nonce and the
// data key sealed under wk.
func appendSealedKey(out []byte, wk *wrapKey, id KeyedHash, dataKey []byte) ([]byte, error) {
	keyNonce, err := randomBytes(nonceSize)
	if err != nil {
		return nil, err
	}
	wrapAEAD, err := newGCM(wk.key)
	if err != nil {
		return nil, err
	}
	out = append(out, blobVersion1)
	out = append(out, wk.id[:]...)
	out = append(out, keyNonce...)
	return wrapAEAD.Seal(out, keyNonce, dataKey, keyAAD(wk.id, id)), nil
}

// unsealKey recovers the data key with the key the blob names. Key IDs are
// not secret, so comparing them in variable time leaks nothing.
func (r *Keyring) unsealKey(id KeyedHash, s sealedBlob) ([]byte, error) {
	err := ErrWrongKey
	for _, wk := range r.keys.wrap {
		if wk.id != s.keyID {
			continue
		}
		wrapAEAD, gerr := newGCM(wk.key)
		if gerr != nil {
			return nil, gerr
		}
		dataKey, oerr := wrapAEAD.Open(nil, s.keyNonce, s.sealedKey, keyAAD(wk.id, id))
		if oerr == nil {
			return dataKey, nil
		}
		// Two wrapping keys could share an ID by chance, so keep
		// trying before reporting the failure.
		err = ErrAuthFailed
	}
	return nil, err
}

func openContent(dataKey []byte, id KeyedHash, s sealedBlob) ([]byte, error) {
	dataAEAD, err := newGCM(dataKey)
	if err != nil {
		return nil, err
	}
	plaintext, err := dataAEAD.Open(nil, s.dataNonce, s.content, contentAAD(id))
	if err != nil {
		return nil, ErrAuthFailed
	}
	return plaintext, nil
}

func keyAAD(keyID [keyIDSize]byte, id KeyedHash) []byte {
	aad := make([]byte, 0, 1+keyIDSize+len(id))
	aad = append(aad, blobVersion1)
	aad = append(aad, keyID[:]...)
	return append(aad, id[:]...)
}

func contentAAD(id KeyedHash) []byte {
	aad := make([]byte, 0, 1+len(id))
	aad = append(aad, blobVersion1)
	return append(aad, id[:]...)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("aes-gcm: %w", err)
	}
	return aead, nil
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("read random bytes: %w", err)
	}
	return b, nil
}

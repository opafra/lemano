// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package crypto holds Lemano's key handling, the encryption of content
// blobs and the keyed hashes that records carry in place of plain content
// hashes.
//
// # Keys
//
// Keys come in two levels, so that changing the passphrase or the key file
// never re-encrypts the stored data.
//
// The store keys are random values of 32 bytes drawn from crypto/rand when
// the store is created ([NewKeyring]): a hash key for keyed hashes and a
// wrapping key that seals each blob's data key. They encrypt and identify
// everything in the store, and they never change when the operator's key
// or passphrase changes.
//
// The provider key, also 32 bytes, comes from a [KeyProvider] and only
// seals the store keys. Two providers exist: [KeyFileProvider] reads a key
// file created by [GenerateKeyFile], and [PassphraseProvider] derives the
// key from a passphrase with PBKDF2-HMAC-SHA-512 (600,000 iterations, a
// 32-byte salt), which makes guessing a passphrase costly. The
// derivation runs once each time the store is opened, not per blob.
// Providers backed by a cloud key service can be added later: they return
// a provider key the same way, and the store keys stay as they are.
//
// [Keyring.Sealed] returns the store keys sealed under the provider key,
// together with the provider's non-secret metadata (such as the PBKDF2
// salt). The caller persists it and passes it to [OpenKeyring] on the next
// run. The byte layout is described in storekeys.go.
//
// HKDF-SHA-256 is used only to tie a value to a key: the key that seals the
// store keys is derived from the provider key under its own label, and
// each wrapping key's 8-byte ID, which names it in sealed blobs, is
// derived from that wrapping key.
//
// # Rotation
//
// Changing the passphrase or the key file seals the same store keys again
// under the new provider key, either explicitly with [Keyring.Reseal] or
// through [OpenKeyring]'s fallback provider: the store keys open with the
// old key and are sealed again under the new one. Blobs are not touched and keyed hashes do not change.
//
// Replacing the wrapping key itself, which is rarely needed, is done with
// [Keyring.RotateWrappingKey]: new blobs use the new key, existing blobs
// still open under the old one, [Keyring.Rewrap] moves each blob to the new
// key by re-sealing its data key without re-encrypting its content, and
// [Keyring.RetireWrappingKeys] then drops the old key. The hash key is never
// rotated, so keyed hashes stay stable for the life of the store.
//
// # Sealed blobs
//
// Each blob is encrypted with AES-256-GCM under a fresh random data key,
// and the data key is itself sealed with AES-256-GCM under the wrapping
// key (envelope encryption). Per-blob data keys keep the number of
// messages under any one key low, which matters for AES-GCM. The blob's
// keyed hash is bound to both encryptions as additional authenticated
// data, so a blob cannot be served in place of another. The byte layout is
// described in blob.go.
//
// # Keyed hashes
//
// A keyed hash is HMAC-SHA-256 under the store's hash key, written
// "hmac-sha256:" followed by 64 lowercase hexadecimal digits. Records are
// not encrypted, and a plain hash of a short secret could be guessed by
// trying candidates; a keyed hash cannot be checked without the key.
//
// # Key file
//
// A key file holds one line: the provider key in Bech32 (BIP 173, without
// its length limit, as age does) under the human-readable part
// "LEMANO-KEY-", in uppercase, followed by a newline. The file has mode
// 0600, and a file that other users can read or write is refused.
//
// # Limits
//
// A key held on the operator's workstation protects a stolen store or a
// stolen backup. It does not protect against a compromised workstation,
// where an attacker can read the key file, the passphrase or the process
// memory. Losing the provider key, or the sealed store keys, makes the
// store unrecoverable, so both must be backed up, the key separately from
// the store.
//
// No function in this package puts key material, passphrases or plaintext
// in an error, and the types that hold keys print without them.
package crypto

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import "errors"

// Errors returned by this package, to be tested with errors.Is. Their text
// never includes key material, passphrases or plaintext.
var (
	// ErrWrongKey means that no available key is the one that sealed the
	// data: for a blob, no wrapping key in the keyring; for store keys, the
	// provider key does not open them, because it is the wrong key or
	// passphrase or because the sealed store keys were altered.
	ErrWrongKey = errors.New("no available key matches the sealed data")

	// ErrAuthFailed means that sealed data did not authenticate: it was
	// altered, truncated past its header, or opened under another blob's
	// keyed hash.
	ErrAuthFailed = errors.New("sealed data failed authentication")

	// ErrTruncated means that sealed data is shorter than the smallest
	// valid blob.
	ErrTruncated = errors.New("sealed data is truncated")

	// ErrMalformed means that sealed data has a length or a field that
	// its format does not allow.
	ErrMalformed = errors.New("sealed data is malformed")

	// ErrUnsupportedVersion means that sealed data starts with a format
	// version this build does not know.
	ErrUnsupportedVersion = errors.New("unsupported sealed data version")

	// ErrShortPassphrase means that a passphrase has fewer than
	// MinPassphraseLength characters.
	ErrShortPassphrase = errors.New("passphrase is shorter than 16 characters")

	// ErrKeyFileExists means that GenerateKeyFile found something already
	// at the key file's path.
	ErrKeyFileExists = errors.New("key file already exists")

	// ErrKeyFilePermissions means that a key file can be read or written
	// by users other than its owner.
	ErrKeyFilePermissions = errors.New("key file is accessible to other users")

	// ErrInvalidKey means that a key has the wrong size or a key file is
	// not in the key file format.
	ErrInvalidKey = errors.New("invalid key")

	// ErrInvalidMetadata means that a key provider's stored metadata is
	// malformed or outside the accepted parameters.
	ErrInvalidMetadata = errors.New("invalid key provider metadata")

	// ErrInvalidKeyedHash means that a string is not a keyed hash in the
	// form "hmac-sha256:<64 lowercase hex digits>".
	ErrInvalidKeyedHash = errors.New("invalid keyed hash")
)

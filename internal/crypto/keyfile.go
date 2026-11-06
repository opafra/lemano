// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DefaultKeyPath returns where the key file lives unless the operator
// chooses another path: $XDG_CONFIG_HOME/lemano/key, or
// ~/.config/lemano/key when XDG_CONFIG_HOME is unset or relative, as the
// XDG Base Directory specification requires. It only computes the path.
func DefaultKeyPath() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "lemano", "key"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("default key path: %w", err)
	}
	return filepath.Join(home, ".config", "lemano", "key"), nil
}

// Key file format: one line holding the 32-byte provider key in Bech32 with
// the human-readable part "lemano-key-", written in uppercase, as age
// writes its secret keys:
//
//	LEMANO-KEY-1<52 data characters><6 checksum characters>\n
//
// The text form can be copied by hand or printed for a backup, and the
// checksum catches a mistyped character. Lowercase is accepted on reading.
const (
	keyFileHRP     = "lemano-key-"
	maxKeyFileSize = 1024
)

// encodeKeyFile returns the key file's content for key.
func encodeKeyFile(key []byte) ([]byte, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("%w: key is %d bytes, want %d", ErrInvalidKey, len(key), KeySize)
	}
	data, err := convertBits(key, 8, 5, true)
	if err != nil {
		return nil, err
	}
	s, err := bech32Encode(keyFileHRP, data)
	if err != nil {
		return nil, err
	}
	return []byte(strings.ToUpper(s) + "\n"), nil
}

// decodeKeyFile parses a key file's content. The error never quotes the
// content.
func decodeKeyFile(content []byte) ([]byte, error) {
	line := strings.TrimSuffix(strings.TrimSuffix(string(content), "\n"), "\r")
	hrp, data, err := bech32Decode(line)
	if err != nil {
		return nil, fmt.Errorf("%w: key file is not a Lemano key: %w", ErrInvalidKey, err)
	}
	if hrp != keyFileHRP {
		return nil, fmt.Errorf("%w: key file does not start with %s1", ErrInvalidKey, strings.ToUpper(keyFileHRP))
	}
	key, err := convertBits(data, 5, 8, false)
	if err != nil {
		return nil, fmt.Errorf("%w: key file is not a Lemano key: %w", ErrInvalidKey, err)
	}
	if len(key) != KeySize {
		clear(key)
		return nil, fmt.Errorf("%w: key file holds %d bytes, want %d", ErrInvalidKey, len(key), KeySize)
	}
	return key, nil
}

// GenerateKeyFile writes a new random provider key of KeySize bytes to
// path, as one line of text, creating the file with mode 0600 and any
// missing parent directories with mode 0700. It never replaces an existing
// file or follows a symbolic link at path: it returns ErrKeyFileExists
// instead.
func GenerateKeyFile(ctx context.Context, path string) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	path = filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create key directory: %w", err)
	}
	key, err := randomBytes(KeySize)
	if err != nil {
		return fmt.Errorf("generate key: %w", err)
	}
	defer clear(key)
	content, err := encodeKeyFile(key)
	if err != nil {
		return fmt.Errorf("encode key: %w", err)
	}
	defer clear(content)

	// O_EXCL makes creation fail if anything, a dangling symbolic link
	// included, is already at path.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create key file %s: %w", path, ErrKeyFileExists)
	}
	if err != nil {
		return fmt.Errorf("create key file: %w", err)
	}
	defer func() {
		if err != nil {
			// The partial file holds no usable key; removing it lets the
			// operator retry.
			_ = os.Remove(path)
		}
	}()
	if _, err := f.Write(content); err != nil {
		_ = f.Close()
		return fmt.Errorf("write key file %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync key file %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close key file %s: %w", path, err)
	}
	return nil
}

// KeyFileProvider reads the provider key from a key file written by
// GenerateKeyFile. It keeps no metadata.
type KeyFileProvider struct {
	// Path is the key file's location, usually DefaultKeyPath.
	Path string
}

// Provide reads the key file. Like OpenSSH with private keys, it refuses a
// file that other users can read or write.
func (p KeyFileProvider) Provide(ctx context.Context, meta []byte) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if len(meta) != 0 {
		// Metadata belongs to a passphrase: the store is sealed by one,
		// not by a key file. A key that does not match, not damage.
		return nil, nil, fmt.Errorf("%w: the store is sealed by a passphrase, not a key file", ErrWrongKey)
	}
	path := filepath.Clean(p.Path)
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("open key file: %w", err)
	}
	// The file is only read, so a failed close loses nothing.
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("stat key file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalidKey, path)
	}
	// Windows does not report Unix permission bits.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, nil, fmt.Errorf("%s has mode %04o, want 0600: %w", path, info.Mode().Perm(), ErrKeyFilePermissions)
	}
	// Read one byte more than the limit so an oversized file is detected
	// without reading all of it.
	content, err := io.ReadAll(io.LimitReader(f, maxKeyFileSize+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read key file: %w", err)
	}
	defer clear(content)
	if len(content) > maxKeyFileSize {
		return nil, nil, fmt.Errorf("%w: %s is larger than a key file", ErrInvalidKey, path)
	}
	key, err := decodeKeyFile(content)
	if err != nil {
		return nil, nil, fmt.Errorf("read key file %s: %w", path, err)
	}
	return key, nil, nil
}

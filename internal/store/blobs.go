// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/opafra/lemano/internal/crypto"
)

// PutBlob encrypts content with the store keys and stores it under the
// keyed hash of its plaintext, which it returns. Content already stored
// is not encrypted or written again, so identical content costs one copy.
// The keyed hash, not a plain hash, names the blob: it cannot be checked
// against a guess without the store keys.
func (s *Store) PutBlob(ctx context.Context, content []byte) (crypto.KeyedHash, error) {
	id := s.keys.Hash(content)
	ok, err := s.HasBlob(ctx, id)
	if err != nil {
		return id, fmt.Errorf("put blob %s: %w", id, err)
	}
	if ok {
		return id, nil
	}
	sealedID, sealed, err := s.keys.Seal(content)
	if err != nil {
		return id, fmt.Errorf("put blob: %w", err)
	}
	if sealedID != id {
		// Seal hashes with the same key; a difference is a bug.
		return id, fmt.Errorf("put blob %s: the sealed blob has another hash", id)
	}
	// Another writer may have stored the same content since the check;
	// the copy already there is just as good.
	if _, err := s.writer.ExecContext(ctx,
		"INSERT INTO blobs (hash, size, sealed) VALUES (?, ?, ?) ON CONFLICT (hash) DO NOTHING",
		id.String(), len(content), sealed); err != nil {
		return id, fmt.Errorf("put blob %s: %w", id, err)
	}
	return id, nil
}

// Blob decrypts and returns the content of the blob id. A blob missing
// from the store gives ErrNotFound; one sealed by another store's keys
// gives crypto.ErrWrongKey; one that was altered gives
// crypto.ErrAuthFailed.
func (s *Store) Blob(ctx context.Context, id crypto.KeyedHash) ([]byte, error) {
	var sealed []byte
	err := s.reader.QueryRowContext(ctx, "SELECT sealed FROM blobs WHERE hash = ?", id.String()).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("blob %s: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("blob %s: %w", id, err)
	}
	content, err := s.keys.Open(id, sealed)
	if err != nil {
		// crypto names the blob already.
		return nil, err
	}
	return content, nil
}

// HasBlob reports whether the blob id is stored, without decrypting it.
func (s *Store) HasBlob(ctx context.Context, id crypto.KeyedHash) (bool, error) {
	ok, err := exists(ctx, s.reader, "SELECT 1 FROM blobs WHERE hash = ?", id.String())
	if err != nil {
		return false, fmt.Errorf("blob %s: %w", id, err)
	}
	return ok, nil
}

// BlobHash returns the keyed hash of content under the store keys, the
// value records carry in place of a plain content hash.
func (s *Store) BlobHash(content []byte) crypto.KeyedHash {
	return s.keys.Hash(content)
}

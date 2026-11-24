// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// maxKeptSize bounds a kept text: a command line is far below it.
const maxKeptSize = 64 << 10

// keptLabel is the label a kept text is sealed under.
func keptLabel(hash string) string { return "kept/" + hash }

// PutKept encrypts text under the store keys, bound to hash (the keyed
// hash a record holds in its place), and stores it. A text already stored
// under hash is not written again. The caller still owns text and wipes
// it.
func (s *Store) PutKept(ctx context.Context, hash string, text []byte) error {
	if hash == "" || len(text) == 0 || len(text) > maxKeptSize {
		return fmt.Errorf("put kept text: %w: a hash and 1 to %d bytes are needed", ErrInvalid, maxKeptSize)
	}
	ok, err := exists(ctx, s.reader, "SELECT 1 FROM kept_texts WHERE hash = ?", hash)
	if err != nil {
		return fmt.Errorf("put kept text %s: %w", hash, err)
	}
	if ok {
		return nil
	}
	sealed, err := s.keys.SealLabelled(keptLabel(hash), text)
	if err != nil {
		return fmt.Errorf("put kept text %s: %w", hash, err)
	}
	// Another writer may have stored the same text since the check; the
	// copy already there is just as good.
	if _, err := s.writer.ExecContext(ctx,
		"INSERT INTO kept_texts (hash, sealed) VALUES (?, ?) ON CONFLICT (hash) DO NOTHING", hash, sealed); err != nil {
		return fmt.Errorf("put kept text %s: %w", hash, err)
	}
	return nil
}

// Kept decrypts and returns the text stored under hash. The caller wipes
// it after use. A text that was never kept gives ErrNotFound; one that was
// altered, or moved from another hash, gives crypto.ErrAuthFailed.
func (s *Store) Kept(ctx context.Context, hash string) ([]byte, error) {
	var sealed []byte
	err := s.reader.QueryRowContext(ctx, "SELECT sealed FROM kept_texts WHERE hash = ?", hash).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("kept text %s: %w", hash, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("kept text %s: %w", hash, err)
	}
	text, err := s.keys.OpenLabelled(keptLabel(hash), sealed)
	if err != nil {
		return nil, fmt.Errorf("kept text %s: %w", hash, err)
	}
	return text, nil
}

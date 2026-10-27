// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// maxSecretSize bounds a secret's value: a password or a private key, the
// largest of which (RSA 16384) is about 13 KiB.
const maxSecretSize = 64 << 10

// SecretInfo describes a stored secret, never its value.
type SecretInfo struct {
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// PutSecret encrypts value under the store keys, bound to name, and stores
// it, replacing the value of an existing secret of that name. It reports
// whether one was replaced. The caller still owns value and wipes it.
func (s *Store) PutSecret(ctx context.Context, name string, value []byte) (bool, error) {
	if name == "" {
		return false, fmt.Errorf("put secret: %w: no name", ErrInvalid)
	}
	if len(value) == 0 || len(value) > maxSecretSize {
		return false, fmt.Errorf("put secret %s: %w: the value must hold 1 to %d bytes", name, ErrInvalid, maxSecretSize)
	}
	sealed, err := s.keys.SealLabelled(secretLabel(name), value)
	if err != nil {
		return false, fmt.Errorf("put secret %s: %w", name, err)
	}
	now := nowMillis()
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("put secret %s: %w", name, err)
	}
	defer func() { _ = tx.Rollback() }() // no-op after Commit
	var exists int
	switch err := tx.QueryRowContext(ctx, "SELECT 1 FROM secrets WHERE name = ?", name).Scan(&exists); {
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx,
			"INSERT INTO secrets (name, sealed, created_at, updated_at) VALUES (?, ?, ?, ?)", name, sealed, now, now)
		if err != nil {
			return false, fmt.Errorf("put secret %s: %w", name, err)
		}
	case err != nil:
		return false, fmt.Errorf("put secret %s: %w", name, err)
	default:
		if _, err := tx.ExecContext(ctx,
			"UPDATE secrets SET sealed = ?, updated_at = ? WHERE name = ?", sealed, now, name); err != nil {
			return false, fmt.Errorf("put secret %s: %w", name, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("put secret %s: %w", name, err)
	}
	return exists == 1, nil
}

// Secret decrypts and returns the value of the secret name. The caller
// wipes it after use. A missing secret gives ErrNotFound; a value that
// was altered, or moved from another name, gives crypto.ErrAuthFailed.
func (s *Store) Secret(ctx context.Context, name string) ([]byte, error) {
	var sealed []byte
	err := s.reader.QueryRowContext(ctx, "SELECT sealed FROM secrets WHERE name = ?", name).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("secret %s: %w", name, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("secret %s: %w", name, err)
	}
	value, err := s.keys.OpenLabelled(secretLabel(name), sealed)
	if err != nil {
		return nil, fmt.Errorf("secret %s: %w", name, err)
	}
	return value, nil
}

// Secrets lists the stored secrets by name, without their values.
func (s *Store) Secrets(ctx context.Context) ([]SecretInfo, error) {
	rows, err := s.reader.QueryContext(ctx, "SELECT name, created_at, updated_at FROM secrets ORDER BY name")
	if err != nil {
		return nil, fmt.Errorf("list secrets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []SecretInfo
	for rows.Next() {
		var info SecretInfo
		var created, updated int64
		if err := rows.Scan(&info.Name, &created, &updated); err != nil {
			return nil, fmt.Errorf("list secrets: %w", err)
		}
		info.CreatedAt, info.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
		out = append(out, info)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list secrets: %w", err)
	}
	return out, nil
}

// DeleteSecret removes the secret name; ErrNotFound when there is none.
func (s *Store) DeleteSecret(ctx context.Context, name string) error {
	res, err := s.writer.ExecContext(ctx, "DELETE FROM secrets WHERE name = ?", name)
	if err != nil {
		return fmt.Errorf("delete secret %s: %w", name, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete secret %s: %w", name, err)
	}
	if n == 0 {
		return fmt.Errorf("secret %s: %w", name, ErrNotFound)
	}
	return nil
}

// secretLabel is the label a secret's value is sealed under.
func secretLabel(name string) string { return "secret/" + name }

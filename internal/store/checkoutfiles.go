// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// maxCheckoutFilesSize bounds the sealed table of one target.
const maxCheckoutFilesSize = 64 << 20

// CheckoutFiles returns what the Checkout kind kept from a target's
// latest pass that read it (opaque to the store: the engine encodes it);
// ErrNotFound when there is none.
func (s *Store) CheckoutFiles(ctx context.Context, target string) ([]byte, error) {
	var sealed []byte
	err := s.reader.QueryRowContext(ctx, "SELECT sealed FROM checkout_files WHERE target = ?", target).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("checkout files of %s: %w", target, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("checkout files of %s: %w", target, err)
	}
	table, err := s.keys.OpenLabelled(checkoutFilesLabel(target), sealed)
	if err != nil {
		return nil, fmt.Errorf("checkout files of %s: %w", target, err)
	}
	return table, nil
}

// PutCheckoutFiles replaces what the Checkout kind kept for a target.
// The target must exist.
func (s *Store) PutCheckoutFiles(ctx context.Context, target string, table []byte) error {
	if target == "" {
		return fmt.Errorf("put checkout files: %w: no target", ErrInvalid)
	}
	if len(table) > maxCheckoutFilesSize {
		return fmt.Errorf("put checkout files of %s: %w: the table is larger than %d bytes", target, ErrInvalid, maxCheckoutFilesSize)
	}
	sealed, err := s.keys.SealLabelled(checkoutFilesLabel(target), table)
	if err != nil {
		return fmt.Errorf("put checkout files of %s: %w", target, err)
	}
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO checkout_files (target, sealed, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT (target) DO UPDATE SET sealed = excluded.sealed, updated_at = excluded.updated_at`,
		target, sealed, nowMillis()); err != nil {
		return fmt.Errorf("put checkout files of %s: %w", target, err)
	}
	return nil
}

// checkoutFilesLabel is the label a target's table is sealed under: a
// table moved to another target's row does not open.
func checkoutFilesLabel(target string) string { return "checkout-files/" + target }

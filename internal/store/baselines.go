// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/opafra/lemano/internal/canonical"
)

// Baseline is the generation an operator accepted as a target's
// reference. It points to the generation and copies nothing.
type Baseline struct {
	// Target is the target's name.
	Target string
	// Seq and Hash name the generation.
	Seq  int64
	Hash canonical.Digest
	// SetAt is when it was set, to the millisecond; the store sets it.
	SetAt time.Time
	// SetBy is the user who set it, empty when not known.
	SetBy string
}

// SetBaseline makes generation b.Seq of b.Target the target's baseline,
// replacing any earlier one, and returns it as stored. b.Hash must be that
// generation's hash: a caller that read the generation cannot point at
// another one by mistake. It fails with ErrNotFound when the target has no
// such generation, and with ErrInvalid when the hash differs.
func (s *Store) SetBaseline(ctx context.Context, b Baseline) (Baseline, error) {
	if b.Target == "" || b.Seq < 0 || b.Hash.IsZero() {
		return Baseline{}, fmt.Errorf("set baseline: %w: target, generation and hash are required", ErrInvalid)
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return Baseline{}, fmt.Errorf("set baseline of %s: %w", b.Target, err)
	}
	defer rollback(tx)
	var hash string
	err = tx.QueryRowContext(ctx, "SELECT hash FROM generations WHERE target = ? AND seq = ?", b.Target, b.Seq).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return Baseline{}, fmt.Errorf("set baseline of %s: generation %d: %w", b.Target, b.Seq, ErrNotFound)
	}
	if err != nil {
		return Baseline{}, fmt.Errorf("set baseline of %s: %w", b.Target, err)
	}
	if hash != b.Hash.String() {
		return Baseline{}, fmt.Errorf("set baseline of %s: %w: generation %d has another hash", b.Target, ErrInvalid, b.Seq)
	}
	now := nowMillis()
	if _, err := tx.ExecContext(ctx, `INSERT INTO baselines (target, seq, hash, set_at, set_by)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (target) DO UPDATE SET
			seq = excluded.seq, hash = excluded.hash, set_at = excluded.set_at, set_by = excluded.set_by`,
		b.Target, b.Seq, hash, now, nullString(b.SetBy)); err != nil {
		return Baseline{}, fmt.Errorf("set baseline of %s: %w", b.Target, err)
	}
	if err := tx.Commit(); err != nil {
		return Baseline{}, fmt.Errorf("set baseline of %s: commit: %w", b.Target, err)
	}
	b.SetAt = time.UnixMilli(now).UTC()
	return b, nil
}

// Baseline returns the baseline of target, or an error wrapping
// ErrNotFound when none was set. A pointer whose hash no longer matches
// its generation is reported as ErrCorrupt.
func (s *Store) Baseline(ctx context.Context, target string) (Baseline, error) {
	var (
		b             = Baseline{Target: target}
		hash, genHash string
		setAt         int64
		setBy         sql.NullString
	)
	err := s.reader.QueryRowContext(ctx, `SELECT b.seq, b.hash, b.set_at, b.set_by, g.hash
		FROM baselines b JOIN generations g ON g.target = b.target AND g.seq = b.seq
		WHERE b.target = ?`, target).Scan(&b.Seq, &hash, &setAt, &setBy, &genHash)
	if errors.Is(err, sql.ErrNoRows) {
		return Baseline{}, fmt.Errorf("baseline of %s: %w", target, ErrNotFound)
	}
	if err != nil {
		return Baseline{}, fmt.Errorf("baseline of %s: %w", target, err)
	}
	if hash != genHash {
		return Baseline{}, fmt.Errorf("baseline of %s: %w: it names generation %d with another hash", target, ErrCorrupt, b.Seq)
	}
	if b.Hash, err = canonical.ParseDigest(hash); err != nil {
		return Baseline{}, fmt.Errorf("baseline of %s: %w: %w", target, ErrCorrupt, err)
	}
	b.SetAt = time.UnixMilli(setAt).UTC()
	b.SetBy = setBy.String
	return b, nil
}

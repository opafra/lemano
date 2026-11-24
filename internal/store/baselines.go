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

// BaselineObject is an object accepted into a baseline from a generation
// other than the baseline's own: its state there stands for its state in
// the baseline.
type BaselineObject struct {
	// Object is the object's identity, "Kind/identity".
	Object string
	// Seq is the generation the object was accepted from.
	Seq int64
	// Present is false when the object is absent from that generation:
	// the baseline then has no such object either.
	Present bool
}

// SetBaseline makes generation b.Seq of b.Target the target's baseline,
// replacing any earlier one and the objects accepted into it, and returns
// it as stored. b.Hash must be that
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
	if _, err := tx.ExecContext(ctx, "DELETE FROM baseline_objects WHERE target = ?", b.Target); err != nil {
		return Baseline{}, fmt.Errorf("set baseline of %s: %w", b.Target, err)
	}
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

// AcceptBaselineObjects adds objects to the baseline of target, each
// accepted from the generation it names, replacing the acceptance of an
// object already accepted. It fails with ErrNotFound when the target has
// no baseline or an object names a generation it does not have.
func (s *Store) AcceptBaselineObjects(ctx context.Context, target string, objs []BaselineObject) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("accept objects into the baseline of %s: %w", target, err)
	}
	defer rollback(tx)
	var one int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM baselines WHERE target = ?", target).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("accept objects into the baseline of %s: %w: it has no baseline", target, ErrNotFound)
	}
	if err != nil {
		return fmt.Errorf("accept objects into the baseline of %s: %w", target, err)
	}
	for _, o := range objs {
		if o.Object == "" || o.Seq < 0 {
			return fmt.Errorf("accept objects into the baseline of %s: %w: an object and a generation are required", target, ErrInvalid)
		}
		err = tx.QueryRowContext(ctx, "SELECT 1 FROM generations WHERE target = ? AND seq = ?", target, o.Seq).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("accept objects into the baseline of %s: generation %d: %w", target, o.Seq, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("accept objects into the baseline of %s: %w", target, err)
		}
		present := 0
		if o.Present {
			present = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO baseline_objects (target, object, seq, present)
			VALUES (?, ?, ?, ?)
			ON CONFLICT (target, object) DO UPDATE SET seq = excluded.seq, present = excluded.present`,
			target, o.Object, o.Seq, present); err != nil {
			return fmt.Errorf("accept objects into the baseline of %s: %w", target, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("accept objects into the baseline of %s: commit: %w", target, err)
	}
	return nil
}

// BaselineObjects returns the objects accepted into the baseline of
// target, sorted by identity; none when it has none or no baseline.
func (s *Store) BaselineObjects(ctx context.Context, target string) ([]BaselineObject, error) {
	rows, err := s.reader.QueryContext(ctx,
		"SELECT object, seq, present FROM baseline_objects WHERE target = ? ORDER BY object", target)
	if err != nil {
		return nil, fmt.Errorf("baseline objects of %s: %w", target, err)
	}
	defer func() { _ = rows.Close() }()
	var out []BaselineObject
	for rows.Next() {
		var (
			o       BaselineObject
			present int
		)
		if err := rows.Scan(&o.Object, &o.Seq, &present); err != nil {
			return nil, fmt.Errorf("baseline objects of %s: %w", target, err)
		}
		o.Present = present == 1
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("baseline objects of %s: %w", target, err)
	}
	return out, nil
}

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

// maxPackageFilesSize bounds the sealed metadata table of one target. A
// large server's packages own a few hundred thousand files; the table is
// compressed before it is sealed.
const maxPackageFilesSize = 256 << 20

// PackageFiles is the metadata of the files a target's packages own, as
// the latest pass saw it, and when the package manager's full check last
// ran whole. Table is opaque to the store: the engine encodes it, and the
// store seals it under the store keys, bound to the target's name.
type PackageFiles struct {
	Target string
	Table  []byte
	// FullCheckAt is when the full check last ran whole; zero when it
	// never did.
	FullCheckAt time.Time
	// FirstCheckSeq is the generation the first full check wrote, whose
	// findings are the starting point rather than changes; nil when it
	// wrote none. Once set it stays: a later put without it keeps it.
	FirstCheckSeq *int64
	UpdatedAt     time.Time
}

// PackageFiles returns a target's package files table; ErrNotFound when
// it has none yet.
func (s *Store) PackageFiles(ctx context.Context, target string) (PackageFiles, error) {
	var (
		sealed  []byte
		full    sql.NullInt64
		first   sql.NullInt64
		updated int64
	)
	err := s.reader.QueryRowContext(ctx,
		"SELECT sealed, full_check_at, first_check_seq, updated_at FROM package_files WHERE target = ?", target).Scan(&sealed, &full, &first, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return PackageFiles{}, fmt.Errorf("package files of %s: %w", target, ErrNotFound)
	}
	if err != nil {
		return PackageFiles{}, fmt.Errorf("package files of %s: %w", target, err)
	}
	table, err := s.keys.OpenLabelled(packageFilesLabel(target), sealed)
	if err != nil {
		return PackageFiles{}, fmt.Errorf("package files of %s: %w", target, err)
	}
	out := PackageFiles{Target: target, Table: table, UpdatedAt: time.UnixMilli(updated).UTC()}
	if full.Valid {
		out.FullCheckAt = time.UnixMilli(full.Int64).UTC()
	}
	if first.Valid {
		out.FirstCheckSeq = &first.Int64
	}
	return out, nil
}

// PutPackageFiles replaces a target's package files table. The target
// must exist.
func (s *Store) PutPackageFiles(ctx context.Context, pf PackageFiles) error {
	if pf.Target == "" {
		return fmt.Errorf("put package files: %w: no target", ErrInvalid)
	}
	if len(pf.Table) > maxPackageFilesSize {
		return fmt.Errorf("put package files of %s: %w: the table is larger than %d bytes", pf.Target, ErrInvalid, maxPackageFilesSize)
	}
	sealed, err := s.keys.SealLabelled(packageFilesLabel(pf.Target), pf.Table)
	if err != nil {
		return fmt.Errorf("put package files of %s: %w", pf.Target, err)
	}
	var full any
	if !pf.FullCheckAt.IsZero() {
		full = pf.FullCheckAt.UnixMilli()
	}
	if _, err := s.writer.ExecContext(ctx, `INSERT INTO package_files (target, sealed, full_check_at, first_check_seq, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (target) DO UPDATE SET sealed = excluded.sealed,
			full_check_at = excluded.full_check_at, updated_at = excluded.updated_at,
			first_check_seq = COALESCE(excluded.first_check_seq, package_files.first_check_seq)`,
		pf.Target, sealed, full, pf.FirstCheckSeq, nowMillis()); err != nil {
		return fmt.Errorf("put package files of %s: %w", pf.Target, err)
	}
	return nil
}

// packageFilesLabel is the label a target's table is sealed under: a
// table moved to another target's row does not open.
func packageFilesLabel(target string) string { return "package-files/" + target }

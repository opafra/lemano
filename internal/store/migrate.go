// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// Migrations are SQL files named NNNN_description.sql, numbered from 0001
// without gaps. File N brings the schema from version N-1 to version N.
// They only move forward: a released file is never edited, and a change
// to the schema is a new file.
//
//go:embed migrations/*.sql
var migrationFiles embed.FS

// applicationID marks the file as a Lemano store in the SQLite header
// ("LMNO"). Migration 0001 sets it.
const applicationID = 0x4c4d4e4f

// migration is one numbered schema step.
type migration struct {
	version int
	name    string
	sql     string
}

// loadMigrations reads the migration files in dir of fsys, in order. It
// fails on a name that does not follow the pattern or a gap in the
// numbering, which would be a mistake in the build, not in the store.
func loadMigrations(fsys fs.FS, dir string) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var out []migration
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		num, _, ok := strings.Cut(name, "_")
		version, err := strconv.Atoi(num)
		if !ok || len(num) != 4 || err != nil || version < 1 {
			return nil, fmt.Errorf("migration file %s: name must be NNNN_description.sql", name)
		}
		if version != len(out)+1 {
			return nil, fmt.Errorf("migration file %s: want version %d next", name, len(out)+1)
		}
		body, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", name, err)
		}
		out = append(out, migration{version: version, name: name, sql: string(body)})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no migration files in %s", dir)
	}
	return out, nil
}

// SchemaVersion returns the newest schema version this package writes,
// the number of its last migration. It returns 0 only if the embedded
// migrations are broken, which the tests rule out.
func SchemaVersion() int {
	migrations, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		return 0
	}
	return migrations[len(migrations)-1].version
}

// schemaVersion reads PRAGMA user_version, where the store keeps the
// version of its schema.
func schemaVersion(ctx context.Context, q querier) (int, error) {
	var v int
	if err := q.QueryRowContext(ctx, "PRAGMA user_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return v, nil
}

// readApplicationID reads PRAGMA application_id.
func readApplicationID(ctx context.Context, q querier) (int64, error) {
	var v int64
	if err := q.QueryRowContext(ctx, "PRAGMA application_id").Scan(&v); err != nil {
		return 0, fmt.Errorf("read application id: %w", err)
	}
	return v, nil
}

// migrate brings the schema up to the last migration, inside one
// transaction: either every pending migration applies and user_version
// moves to the last one, or nothing changes. The version is read inside
// the transaction, which takes the write lock at once (BEGIN IMMEDIATE),
// so two processes opening an old store at the same time apply each
// migration once. It returns the number of migrations applied; on a
// current store it applies none and writes nothing.
func migrate(ctx context.Context, db *sql.DB, migrations []migration) (int, error) {
	latest := migrations[len(migrations)-1].version

	// A read first, outside any write transaction, so that opening a
	// current store never takes the write lock.
	current, err := schemaVersion(ctx, db)
	if err != nil {
		return 0, err
	}
	if current > latest {
		return 0, &SchemaError{Have: current, Supported: latest}
	}
	if current == latest {
		return 0, nil
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin migration: %w", err)
	}
	defer rollback(tx)
	applied, err := applyPending(ctx, tx, migrations)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit migrations: %w", err)
	}
	return applied, nil
}

// applyPending applies, inside tx, the migrations after the schema version
// that tx reads, and moves user_version along with them.
func applyPending(ctx context.Context, tx *sql.Tx, migrations []migration) (int, error) {
	latest := migrations[len(migrations)-1].version
	current, err := schemaVersion(ctx, tx)
	if err != nil {
		return 0, err
	}
	if current > latest {
		return 0, &SchemaError{Have: current, Supported: latest}
	}
	applied := 0
	for _, m := range migrations[current:] {
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			return 0, fmt.Errorf("apply migration %s: %w", m.name, err)
		}
		// PRAGMA takes no bound parameters; the version is an integer
		// from the file name.
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = "+strconv.Itoa(m.version)); err != nil {
			return 0, fmt.Errorf("record schema version %d: %w", m.version, err)
		}
		applied++
	}
	return applied, nil
}

// querier is what *sql.DB, *sql.Conn and *sql.Tx have in common for
// reading.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

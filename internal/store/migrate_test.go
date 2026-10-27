// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"
)

// schemaSnapshot returns the store's schema as SQLite records it, and its
// version.
func schemaSnapshot(t *testing.T, s *Store) (int, []string) {
	t.Helper()
	ctx := context.Background()
	v, err := schemaVersion(ctx, s.reader)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.reader.QueryContext(ctx, "SELECT type || ' ' || name || ': ' || COALESCE(sql, '') FROM sqlite_schema ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return v, out
}

func embeddedMigrations(t *testing.T) []migration {
	t.Helper()
	m, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	return m
}

// TestMigrationsFreshAndCurrent is acceptance item 5: migrations apply on
// a fresh store and are no-ops on a current one.
func TestMigrationsFreshAndCurrent(t *testing.T) {
	ctx := context.Background()
	migrations := embeddedMigrations(t)
	latest := migrations[len(migrations)-1].version

	s, keys := newTestStoreAt(t)
	version, schema := schemaSnapshot(t, s)
	if version != latest {
		t.Fatalf("fresh store at schema version %d, want %d", version, latest)
	}
	for _, table := range []string{"targets", "generations", "objects", "blobs", "passes", "locks", "keyring", "baselines"} {
		if !containsPrefix(schema, "table "+table+": ") {
			t.Errorf("fresh store has no table %s", table)
		}
	}

	// Applying the migrations again does nothing.
	applied, err := migrate(ctx, s.writer, migrations)
	if err != nil {
		t.Fatalf("migrate on a current store: %v", err)
	}
	if applied != 0 {
		t.Errorf("migrate on a current store applied %d migrations, want 0", applied)
	}

	// Nor does opening it again, and the file is not rewritten.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	s2, err := Open(ctx, s.Path(), keys)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	version2, schema2 := schemaSnapshot(t, s2)
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	if version2 != version {
		t.Errorf("schema version after reopening = %d, want %d", version2, version)
	}
	if diff := cmp.Diff(schema, schema2); diff != "" {
		t.Errorf("schema changed on reopening (-before +after):\n%s", diff)
	}
	after, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("opening a current store rewrote the database file")
	}
}

func containsPrefix(lines []string, prefix string) bool {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}

// withMigration returns the embedded migrations followed by one more.
func withMigration(t *testing.T, body string) []migration {
	t.Helper()
	fsys := fstest.MapFS{}
	for _, m := range embeddedMigrations(t) {
		fsys["m/"+m.name] = &fstest.MapFile{Data: []byte(m.sql)}
	}
	next := len(fsys) + 1
	fsys["m/"+pad4(next)+"_next.sql"] = &fstest.MapFile{Data: []byte(body)}
	m, err := loadMigrations(fsys, "m")
	if err != nil {
		t.Fatalf("loadMigrations: %v", err)
	}
	return m
}

func pad4(n int) string {
	s := strconv.Itoa(n)
	return strings.Repeat("0", 4-len(s)) + s
}

func TestMigrateOlderStore(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	migrations := withMigration(t, "ALTER TABLE targets ADD COLUMN note TEXT;\nUPDATE targets SET note = 'migrated';")

	applied, err := migrate(ctx, s.writer, migrations)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if applied != 1 {
		t.Errorf("applied %d migrations, want 1", applied)
	}
	if v, _ := schemaSnapshot(t, s); v != len(migrations) {
		t.Errorf("schema version = %d, want %d", v, len(migrations))
	}
	var note string
	if err := s.reader.QueryRowContext(ctx, "SELECT note FROM targets WHERE name = 'web-07'").Scan(&note); err != nil || note != "migrated" {
		t.Errorf("migrated row: note = %q, %v", note, err)
	}
	if applied, err := migrate(ctx, s.writer, migrations); err != nil || applied != 0 {
		t.Errorf("second migrate: applied %d, err %v; want 0, nil", applied, err)
	}
}

func TestMigrationFailureRollsBack(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	versionBefore, schemaBefore := schemaSnapshot(t, s)

	// The first statement succeeds, the second fails: neither may stay.
	migrations := withMigration(t, "CREATE TABLE extra (x INTEGER);\nINSERT INTO no_such_table VALUES (1);")
	if _, err := migrate(ctx, s.writer, migrations); err == nil {
		t.Fatal("a failing migration succeeded")
	}
	versionAfter, schemaAfter := schemaSnapshot(t, s)
	if versionAfter != versionBefore {
		t.Errorf("schema version after a failed migration = %d, want %d", versionAfter, versionBefore)
	}
	if diff := cmp.Diff(schemaBefore, schemaAfter); diff != "" {
		t.Errorf("a failed migration left changes (-before +after):\n%s", diff)
	}
}

func TestNewerSchemaRefused(t *testing.T) {
	ctx := context.Background()
	s, keys := newTestStoreAt(t)
	latest := len(embeddedMigrations(t))
	rawExec(t, s, "PRAGMA user_version = "+strconv.Itoa(latest+1))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}

	_, err = Open(ctx, s.Path(), keys)
	if !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("Open: err = %v, want ErrNewerSchema", err)
	}
	var se *SchemaError
	if !errors.As(err, &se) || se.Have != latest+1 || se.Supported != latest {
		t.Errorf("SchemaError = %+v, want Have %d, Supported %d", se, latest+1, latest)
	}
	after, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("refusing a newer store changed its file")
	}

	// migrate refuses it too, when called on its own.
	s2, err := openPools(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s2.Close() }()
	if _, err := migrate(ctx, s2.writer, embeddedMigrations(t)); !errors.Is(err, ErrNewerSchema) {
		t.Errorf("migrate: err = %v, want ErrNewerSchema", err)
	}
}

func TestOpenUnfinishedStore(t *testing.T) {
	// A store whose creation stopped before the keys were written.
	ctx := context.Background()
	s, keys := newTestStoreAt(t)
	rawExec(t, s, "DELETE FROM keyring")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, s.Path(), keys); !errors.Is(err, ErrNotStore) {
		t.Errorf("Open: err = %v, want ErrNotStore", err)
	}
}

func TestLoadMigrations(t *testing.T) {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	tests := []struct {
		name    string
		fsys    fstest.MapFS
		want    []int
		wantErr bool
	}{
		{"in order", fstest.MapFS{"m/0001_a.sql": file("a"), "m/0002_b.sql": file("b"), "m/README": file("x")}, []int{1, 2}, false},
		{"gap", fstest.MapFS{"m/0001_a.sql": file("a"), "m/0003_c.sql": file("c")}, nil, true},
		{"starts at two", fstest.MapFS{"m/0002_b.sql": file("b")}, nil, true},
		{"no underscore", fstest.MapFS{"m/0001.sql": file("a")}, nil, true},
		{"short number", fstest.MapFS{"m/1_a.sql": file("a")}, nil, true},
		{"not a number", fstest.MapFS{"m/abcd_a.sql": file("a")}, nil, true},
		{"zero", fstest.MapFS{"m/0000_a.sql": file("a")}, nil, true},
		{"empty", fstest.MapFS{"m/README": file("x")}, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadMigrations(tt.fsys, "m")
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			var versions []int
			for _, m := range got {
				versions = append(versions, m.version)
			}
			if diff := cmp.Diff(tt.want, versions); diff != "" {
				t.Errorf("versions (-want +got):\n%s", diff)
			}
		})
	}
}

// A version of Lemano from before reverts, which knows migrations 1 to 3
// only, refuses a store that holds them as newer, not as corrupt.
func TestOlderLemanoRefusesAStoreWithReverts(t *testing.T) {
	ctx := context.Background()
	if SchemaVersion() < 4 {
		t.Fatalf("schema version %d: reverts need version 4", SchemaVersion())
	}
	s := newTestStore(t)
	var older []migration
	for _, m := range embeddedMigrations(t) {
		if m.version <= 3 {
			older = append(older, m)
		}
	}
	_, err := migrate(ctx, s.writer, older)
	var se *SchemaError
	if !errors.As(err, &se) || se.Have != SchemaVersion() || se.Supported != 3 || errors.Is(err, ErrCorrupt) {
		t.Errorf("migrate with the migrations of an older version: %v; want the store refused as newer", err)
	}
}

func TestSchemaVersion(t *testing.T) {
	migrations, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := SchemaVersion(), len(migrations); got != want || got < 1 {
		t.Errorf("SchemaVersion() = %d, want %d", got, want)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/crypto"
)

// testKeys makes a key file in a temporary directory and returns a key
// file provider for it.
func testKeys(t testing.TB) Keys {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key")
	if err := crypto.GenerateKeyFile(context.Background(), path); err != nil {
		t.Fatalf("GenerateKeyFile: %v", err)
	}
	return Keys{Provider: crypto.KeyFileProvider{Path: path}}
}

// newTestStore creates a store in a temporary directory, closed when the
// test ends.
func newTestStore(t testing.TB) *Store {
	t.Helper()
	s, _ := newTestStoreAt(t)
	return s
}

func newTestStoreAt(t testing.TB) (*Store, Keys) {
	t.Helper()
	keys := testKeys(t)
	s, err := Create(context.Background(), filepath.Join(t.TempDir(), "lemano", "lemano.db"), keys)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, keys
}

// testTime is a fixed instant for records whose bytes tests compare.
var testTime = time.Date(2026, 11, 4, 9, 12, 31, 0, time.UTC)

// putTestTarget stores a minimal target named name.
func putTestTarget(t testing.TB, s *Store, name string) {
	t.Helper()
	spec := `{"connector":{"type":"ssh","host":"` + name + `.example.net","credential":"agent"}}`
	if err := s.PutTarget(context.Background(), Target{Name: name, Spec: json.RawMessage(spec)}); err != nil {
		t.Fatalf("PutTarget(%s): %v", name, err)
	}
}

// testUID is the targetUid of the test generations.
const testUID = "019a4b2c-0000-7000-8000-0000000000aa"

// testGeneration returns a discover generation of target with the given
// hostname fact and objects.
func testGeneration(target, hostname string, objects map[string]canonical.Digest) Generation {
	return Generation{
		Target:    target,
		TargetUID: testUID,
		CreatedAt: testTime,
		Engine:    Engine{Version: "0.1.0"},
		Trigger:   Trigger{Type: TriggerDiscover, Run: "run-019a4b2c-0000-7000-8000-000000000001", Via: "cli"},
		Status:    StatusComplete,
		Observation: &Observation{ //nolint:gosec // G101: PassID is a discovery pass ID, not a password
			PassID:     "pass-019a4b2c-0000-7000-8000-000000000002",
			StartedAt:  testTime.Add(-11 * time.Second),
			FinishedAt: testTime.Add(-2 * time.Second),
			Facts:      json.RawMessage(`{"family":"debian","hostname":"` + hostname + `","os":{"id":"debian","versionId":"12"}}`),
		},
		Objects: objects,
	}
}

func mustAppend(t testing.TB, s *Store, g Generation) Generation {
	t.Helper()
	got, err := s.AppendGeneration(context.Background(), g, nil)
	if err != nil {
		t.Fatalf("AppendGeneration: %v", err)
	}
	return got
}

// rawExec runs SQL on the store's writer connection, standing in for
// someone who edits the database file behind the store's back.
func rawExec(t testing.TB, s *Store, query string, args ...any) {
	t.Helper()
	if _, err := s.writer.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func TestCreateFileModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not report Unix permission bits")
	}
	dir := filepath.Join(t.TempDir(), "data", "lemano")
	path := filepath.Join(dir, "lemano.db")
	s, err := Create(context.Background(), path, testKeys(t))
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	defer func() { _ = s.Close() }()
	// A write makes SQLite create the log and shared-memory files.
	putTestTarget(t, s, "web-07")

	tests := []struct {
		path string
		want fs.FileMode
	}{
		{dir, fs.ModeDir | 0o700},
		{filepath.Dir(dir), fs.ModeDir | 0o700},
		{path, 0o600},
		{path + "-wal", 0o600},
		{path + "-shm", 0o600},
	}
	for _, tt := range tests {
		info, err := os.Stat(tt.path)
		if err != nil {
			t.Errorf("stat %s: %v", tt.path, err)
			continue
		}
		if got := info.Mode() & (fs.ModeDir | fs.ModePerm); got != tt.want {
			t.Errorf("mode of %s = %v, want %v", filepath.Base(tt.path), got, tt.want)
		}
	}
}

func TestCreateRefusesExisting(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStoreAt(t)
	if _, err := Create(ctx, s.Path(), testKeys(t)); !errors.Is(err, ErrStoreExists) {
		t.Errorf("Create over a store: err = %v, want ErrStoreExists", err)
	}

	other := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(other, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(ctx, other, testKeys(t)); !errors.Is(err, ErrStoreExists) {
		t.Errorf("Create over a file: err = %v, want ErrStoreExists", err)
	}
	b, err := os.ReadFile(other) //nolint:gosec // the test reads the file it created in its temporary directory
	if err != nil || string(b) != "keep me" {
		t.Errorf("the existing file was changed: %q, %v", b, err)
	}
}

func TestCreateLeavesNothingOnFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lemano.db")
	missing := Keys{Provider: crypto.KeyFileProvider{Path: filepath.Join(t.TempDir(), "no-such-key")}}
	if _, err := Create(context.Background(), path, missing); err == nil {
		t.Fatal("Create with an unreadable key succeeded")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a failed Create left %s behind (stat: %v)", path, err)
	}
}

func TestOpen(t *testing.T) {
	ctx := context.Background()
	s, keys := newTestStoreAt(t)
	putTestTarget(t, s, "web-07")
	id, err := s.PutBlob(ctx, []byte("PermitRootLogin no\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(ctx, s.Path(), keys)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if _, err := s2.Target(ctx, "web-07"); err != nil {
		t.Errorf("target after reopen: %v", err)
	}
	content, err := s2.Blob(ctx, id)
	if err != nil || string(content) != "PermitRootLogin no\n" {
		t.Errorf("blob after reopen = %q, %v", content, err)
	}
}

func TestOpenRefuses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	textFile := filepath.Join(dir, "text.db")
	if err := os.WriteFile(textFile, bytes.Repeat([]byte("not a database "), 100), 0o600); err != nil {
		t.Fatal(err)
	}

	// An SQLite database made by some other program.
	foreign := filepath.Join(dir, "foreign.db")
	db, err := sql.Open("sqlite", foreign)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		path string
		want error
	}{
		{"missing file", filepath.Join(dir, "missing.db"), ErrNoStore},
		{"directory", dir, ErrNotStore},
		{"not a database", textFile, ErrNotStore},
		{"another program's database", foreign, ErrNotStore},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before, _ := os.ReadFile(tt.path)
			s, err := Open(ctx, tt.path, testKeys(t))
			if err == nil {
				_ = s.Close()
			}
			if !errors.Is(err, tt.want) {
				t.Fatalf("Open: err = %v, want %v", err, tt.want)
			}
			after, _ := os.ReadFile(tt.path)
			if !bytes.Equal(before, after) {
				t.Error("Open changed the file it refused")
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "missing.db")); !errors.Is(err, fs.ErrNotExist) {
		t.Error("Open created a store where there was none")
	}
}

func TestOpenWrongKey(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStoreAt(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_, err := Open(ctx, s.Path(), testKeys(t))
	if !errors.Is(err, crypto.ErrWrongKey) {
		t.Fatalf("Open with another key: err = %v, want crypto.ErrWrongKey", err)
	}
}

func TestOpenFallbackReseals(t *testing.T) {
	ctx := context.Background()
	s, oldKeys := newTestStoreAt(t)
	id, err := s.PutBlob(ctx, []byte("content"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	newKeys := testKeys(t)

	s2, err := Open(ctx, s.Path(), Keys{Provider: newKeys.Provider, Fallback: oldKeys.Provider})
	if err != nil {
		t.Fatalf("Open with the old key as fallback: %v", err)
	}
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}

	s3, err := Open(ctx, s.Path(), newKeys)
	if err != nil {
		t.Fatalf("Open with the new key alone: %v", err)
	}
	defer func() { _ = s3.Close() }()
	if got, err := s3.Blob(ctx, id); err != nil || string(got) != "content" {
		t.Errorf("blob after resealing = %q, %v", got, err)
	}
	if _, err := Open(ctx, s.Path(), oldKeys); !errors.Is(err, crypto.ErrWrongKey) {
		t.Errorf("Open with the replaced key: err = %v, want crypto.ErrWrongKey", err)
	}
}

func TestConnectionSettings(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	tests := []struct {
		name   string
		db     *sql.DB
		pragma string
		want   string
	}{
		{"writer journal mode", s.writer, "journal_mode", "wal"},
		{"reader journal mode", s.reader, "journal_mode", "wal"},
		{"writer synchronous", s.writer, "synchronous", "2"},
		{"writer foreign keys", s.writer, "foreign_keys", "1"},
		{"reader foreign keys", s.reader, "foreign_keys", "1"},
		{"writer busy timeout", s.writer, "busy_timeout", "10000"},
		{"reader busy timeout", s.reader, "busy_timeout", "10000"},
		{"writer query only", s.writer, "query_only", "0"},
		{"reader query only", s.reader, "query_only", "1"},
		{"journal size limit", s.writer, "journal_size_limit", "67108864"},
		{"application id", s.reader, "application_id", "1280134735"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got string
			if err := tt.db.QueryRowContext(ctx, "PRAGMA "+tt.pragma).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("PRAGMA %s = %s, want %s", tt.pragma, got, tt.want)
			}
		})
	}

	if _, err := s.reader.ExecContext(ctx, "DELETE FROM targets"); err == nil {
		t.Error("the reader connection accepted a write")
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/srv/data")
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/srv/data", "lemano", "lemano.db"); got != want {
		t.Errorf("DefaultPath with XDG_DATA_HOME = %s, want %s", got, want)
	}

	// A relative value is ignored, as the XDG specification requires.
	t.Setenv("XDG_DATA_HOME", "relative/data")
	t.Setenv("HOME", "/home/alice")
	got, err = DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if want := filepath.Join("/home/alice", ".local", "share", "lemano", "lemano.db"); got != want {
			t.Errorf("DefaultPath = %s, want %s", got, want)
		}
	}
}

func TestDSNEscapesPath(t *testing.T) {
	got := dsn("/tmp/odd?dir#x/lemano.db", roleReader)
	want := "file:/tmp/odd%3Fdir%23x/lemano.db?"
	if len(got) < len(want) || got[:len(want)] != want {
		t.Errorf("dsn = %s, want it to start with %s", got, want)
	}
}

func TestOddPath(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "odd?name#1", "lemano.db")
	keys := testKeys(t)
	s, err := Create(ctx, path, keys)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	putTestTarget(t, s, "web-07")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the store is not at %s: %v", path, err)
	}
	s, err = Open(ctx, path, keys)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	if _, err := s.Target(ctx, "web-07"); err != nil {
		t.Error(err)
	}
}

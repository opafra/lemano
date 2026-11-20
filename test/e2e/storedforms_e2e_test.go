// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	// The driver the store uses, registered as "sqlite".
	_ "modernc.org/sqlite"
)

// sqliteMagic starts every SQLite database file.
var sqliteMagic = []byte("SQLite format 3\x00")

// storedValue is one column of one row of a database, as SQLite returns it.
type storedValue struct {
	// where names the table and column, for a failure message.
	where string
	data  []byte
}

// storedValues returns every column of every row of the database at path.
// SQLite joins a value split across overflow pages. It reads a copy with
// its -wal and -shm, because opening a database can checkpoint it.
func storedValues(path string) ([]storedValue, error) {
	dir, err := os.MkdirTemp("", "lemano-stored-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	copyPath := filepath.Join(dir, "copy.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := copyFile(path+suffix, copyPath+suffix, 0o600); err != nil {
			if suffix != "" && os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "query_only(1)")
	db, err := sql.Open("sqlite", "file:"+copyPath+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	tables, err := queryStrings(ctx, db, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list the tables of %s: %w", filepath.Base(path), err)
	}
	var values []storedValue
	for _, table := range tables {
		rows, err := readTable(ctx, db, table)
		if err != nil {
			return nil, fmt.Errorf("read %s of %s: %w", table, filepath.Base(path), err)
		}
		values = append(values, rows...)
	}
	return values, nil
}

// readTable returns every column of every row of table.
func readTable(ctx context.Context, db *sql.DB, table string) ([]storedValue, error) {
	// The name is the database's own; quoting keeps any name valid.
	rows, err := db.QueryContext(ctx, `SELECT * FROM "`+strings.ReplaceAll(table, `"`, `""`)+`"`) //nolint:gosec // see above
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var values []storedValue
	for rows.Next() {
		row := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range row {
			var data []byte
			switch v := v.(type) {
			case nil:
				continue
			case []byte:
				data = v
			case string:
				data = []byte(v)
			case int64:
				data = []byte(strconv.FormatInt(v, 10))
			case float64:
				data = []byte(strconv.FormatFloat(v, 'g', -1, 64))
			default:
				data = []byte(fmt.Sprint(v))
			}
			values = append(values, storedValue{where: table + "." + cols[i], data: data})
		}
	}
	return values, rows.Err()
}

// queryStrings returns the first column of every row of a query.
func queryStrings(ctx context.Context, db *sql.DB, query string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// storeText returns the test's store as storeTextOf does.
func storeText(t *testing.T, e *env) string {
	t.Helper()
	text, err := storeTextOf(e.storePath())
	if err != nil {
		t.Fatalf("read the store: %v", err)
	}
	return text
}

// storeTextOf returns the raw bytes of the store's files, then every stored
// value, as one text. A value is absent from the store when it is not in it.
func storeTextOf(path string) (string, error) {
	var b strings.Builder
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, err := os.ReadFile(path + suffix) //nolint:gosec // the store the test's own run wrote
		if err != nil {
			if suffix != "" && os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		b.Write(data)
		b.WriteString("\x00\n")
	}
	values, err := storedValues(path)
	if err != nil {
		return "", err
	}
	for _, v := range values {
		b.Write(v.data)
		b.WriteString("\x00\n")
	}
	return b.String(), nil
}

// isSQLite reports whether data starts like a SQLite database.
func isSQLite(data []byte) bool { return bytes.HasPrefix(data, sqliteMagic) }

// TestStoredFormsSeeWhatBytesMiss keeps the scans honest: a value split
// across overflow pages, or only in the write-ahead log, must be found.
func TestStoredFormsSeeWhatBytesMiss(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "store.db")

	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	ctx := t.Context()
	// The log fixes the page size, so set it first.
	for _, stmt := range []string{
		`PRAGMA page_size = 512`,
		`CREATE TABLE docs (id INTEGER PRIMARY KEY, document TEXT NOT NULL)`,
		`PRAGMA journal_mode = WAL`,
		`PRAGMA wal_autocheckpoint = 0`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}

	// Each marker sits at another offset, so some cross a page boundary.
	needle := func(i int) string { return fmt.Sprintf("needle-%03d-split-across-overflow-pages", i) }
	const rows = 120
	for i := range rows {
		doc := strings.Repeat("a", 2000+5*i) + needle(i) + strings.Repeat("b", 3000)
		if _, err := db.ExecContext(ctx, `INSERT INTO docs (document) VALUES (?)`, doc); err != nil {
			t.Fatal(err)
		}
	}
	// Checkpoint: the file holds the values, the log nothing.
	if _, err := db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	raw := readFile(t, path)
	text, err := storeTextOf(path)
	if err != nil {
		t.Fatal(err)
	}
	var split int
	splitAt := -1
	for i := range rows {
		inRaw, inText := strings.Contains(raw, needle(i)), strings.Contains(text, needle(i))
		if !inText {
			t.Fatalf("storeTextOf lacks %s: a stored value is missed", needle(i))
		}
		if !inRaw {
			split++
			splitAt = i
		}
	}
	if split == 0 {
		t.Fatal("every marker is in a run of the file's bytes: no value was split across pages, the test proves nothing")
	}
	t.Logf("%d of %d markers are split across pages: a raw search of the file misses them", split, rows)

	// A value only in the log.
	const inLog = "needle-only-in-the-log"
	if _, err := db.ExecContext(ctx, `INSERT INTO docs (document) VALUES (?)`, inLog); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(readFile(t, path), inLog) {
		t.Fatal("the value reached the file before the log was read")
	}
	if text, err := storeTextOf(path); err != nil || !strings.Contains(text, inLog) {
		t.Errorf("storeTextOf missed a value only in the write-ahead log (err %v)", err)
	}

	// The scan names the table and column, and leaves the log unchanged.
	log := readFile(t, path+"-wal")
	got, err := findInFiles(secrets{"in the log": inLog, "split": needle(splitAt), "absent": "not-anywhere-at-all"}, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(dir, "store.db-wal") + " contains in the log",
		filepath.Join(dir, "store.db") + " (docs.document) contains in the log",
		filepath.Join(dir, "store.db") + " (docs.document) contains split",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("findInFiles = %q, want %q", got, want)
	}
	if readFile(t, path+"-wal") != log {
		t.Error("the scan changed the write-ahead log of the store it examined")
	}
}

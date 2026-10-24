// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/opafra/lemano/internal/crypto"

	// The SQLite driver, registered as "sqlite": a translation of SQLite's
	// C code to Go, so the binary stays static without cgo.
	_ "modernc.org/sqlite"
)

// Connection settings, the same for every connection.
const (
	// busyTimeout is how long a statement waits for a lock held by another
	// connection before failing with SQLITE_BUSY. Writes are short (one
	// pass, one transaction), so a wait of this length means something is
	// stuck rather than slow.
	busyTimeout = 10 * time.Second

	// journalSizeLimit caps the size the write-ahead log keeps on disk
	// after a checkpoint, so one large write does not leave a large file
	// behind.
	journalSizeLimit = 64 << 20

	// maxReaders bounds the connections that read at the same time.
	maxReaders = 8
)

// Store is a Lemano store: one SQLite file holding the targets, their
// generations, the object records and encrypted blobs they refer to, the
// log of discovery passes, and the per-target locks.
//
// A Store is safe for concurrent use. Reads run while a write is in
// progress, in this process or another (SQLite's write-ahead log); writes
// are serialised, one transaction at a time, across every process that
// opens the file.
type Store struct {
	path string
	// writer has a single connection, and each of its transactions starts
	// with BEGIN IMMEDIATE, so a transaction holds the write lock from its
	// first statement and never fails half-way to upgrade a read lock.
	writer *sql.DB
	// reader serves reads. Its connections are read-only (query_only), and
	// a read transaction sees one consistent snapshot even while a writer
	// commits.
	reader *sql.DB
	keys   *crypto.Keyring
}

// Keys says how to obtain the provider key that seals the store keys.
type Keys struct {
	// Provider supplies the provider key. It is required.
	Provider crypto.KeyProvider
	// Fallback, if set, is tried when Provider does not open the store
	// keys; on success the store keys are sealed again under Provider.
	// This is how a key file or passphrase is replaced. Create ignores it.
	Fallback crypto.KeyProvider
}

// DefaultPath returns where the store lives unless the operator chooses
// another path: $XDG_DATA_HOME/lemano/lemano.db, or
// ~/.local/share/lemano/lemano.db when XDG_DATA_HOME is unset or relative,
// as the XDG Base Directory specification requires. It only computes the
// path.
func DefaultPath() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" && filepath.IsAbs(dir) {
		return filepath.Join(dir, "lemano", "lemano.db"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("default store path: %w", err)
	}
	return filepath.Join(home, ".local", "share", "lemano", "lemano.db"), nil
}

// Create creates a new store at path with fresh random store keys sealed
// under keys.Provider. The directory is created with mode 0700 if it is
// missing, and the database file with mode 0600; the files SQLite adds
// beside it (path-wal, path-shm) take the same mode. Create never replaces
// anything: if a file exists at path it returns ErrStoreExists.
func Create(ctx context.Context, path string, keys Keys) (*Store, error) {
	if keys.Provider == nil {
		return nil, errors.New("create store: no key provider")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("create store: %w", err)
	}
	migrations, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		return nil, fmt.Errorf("create store: %w", err)
	}
	// The provider may take a while (a passphrase goes through PBKDF2),
	// so the keys are made before any file exists.
	keyring, err := crypto.NewKeyring(ctx, keys.Provider)
	if err != nil {
		return nil, fmt.Errorf("create store: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create store directory: %w", err)
	}
	// O_EXCL makes creation fail if anything, a dangling symbolic link
	// included, is already at path. SQLite then opens the empty file as an
	// empty database and keeps its mode.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // creating the store at the operator's chosen path is the point
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("create store %s: %w", path, ErrStoreExists)
	}
	if err != nil {
		return nil, fmt.Errorf("create store: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("create store: %w", err)
	}

	s, err := openPools(path)
	if err == nil {
		err = s.initialise(ctx, migrations, keyring)
	}
	if err != nil {
		// Nothing usable was made: remove it all so the operator can
		// retry.
		if s != nil {
			_ = s.Close()
		}
		for _, p := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
			_ = os.Remove(p)
		}
		return nil, fmt.Errorf("create store %s: %w", path, err)
	}
	return s, nil
}

// initialise applies the migrations to a new, empty database and stores
// the sealed store keys, in one transaction, so a store either has its
// schema and its keys or is empty.
func (s *Store) initialise(ctx context.Context, migrations []migration, keyring *crypto.Keyring) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer rollback(tx)
	if _, err := applyPending(ctx, tx, migrations); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO keyring (id, sealed, updated_at) VALUES (1, ?, ?)",
		keyring.Sealed(), nowMillis()); err != nil {
		return fmt.Errorf("store keys: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	s.keys = keyring
	return nil
}

// Open opens an existing store, created by Create. It refuses a file that
// is not a Lemano store (ErrNotStore) and a store written by a newer
// version of Lemano (ErrNewerSchema), and applies any pending migrations
// to a store from an older version. The store keys are opened with
// keys.Provider, or keys.Fallback as described in Keys; a wrong key gives
// an error that wraps crypto.ErrWrongKey.
func Open(ctx context.Context, path string, keys Keys) (*Store, error) {
	if keys.Provider == nil {
		return nil, errors.New("open store: no key provider")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	migrations, err := loadMigrations(migrationFiles, "migrations")
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("open store %s: %w", path, ErrNoStore)
	}
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("open store %s: not a regular file: %w", path, ErrNotStore)
	}

	// The file is checked through a connection that sets nothing, so a
	// file that is not a Lemano store is left exactly as it was: the
	// pools' first connection would switch it to WAL mode.
	if err := checkFile(ctx, path, migrations); err != nil {
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	s, err := openPools(path)
	if err != nil {
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	if err := s.open(ctx, migrations, keys); err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("open store %s: %w", path, err)
	}
	return s, nil
}

// open opens the store keys and applies pending migrations. The keys are
// opened before any migration runs, so a wrong key leaves an old store
// exactly as it was.
func (s *Store) open(ctx context.Context, migrations []migration, keys Keys) error {
	if err := s.openKeys(ctx, keys); err != nil {
		return err
	}
	if _, err := migrate(ctx, s.writer, migrations); err != nil {
		return err
	}
	return nil
}

// checkFile refuses a database that is not a Lemano store, one whose
// creation never finished, and one with a newer schema. It reads the file
// through a read-only connection with no settings, which changes nothing.
func checkFile(ctx context.Context, path string, migrations []migration) error {
	db, err := sql.Open("sqlite", dsn(path, roleProbe))
	if err != nil {
		return err
	}
	// Only read from; a close error loses nothing.
	defer func() { _ = db.Close() }()
	version, err := schemaVersion(ctx, db)
	if err != nil {
		// SQLite reports a file that is not a database here.
		return fmt.Errorf("%w: %w", ErrNotStore, err)
	}
	latest := migrations[len(migrations)-1].version
	if version > latest {
		return &SchemaError{Have: version, Supported: latest}
	}
	appID, err := readApplicationID(ctx, db)
	if err != nil {
		return err
	}
	if version == 0 || appID != applicationID {
		return ErrNotStore
	}
	return nil
}

// openKeys opens the sealed store keys and, when the fallback provider
// opened them, persists them sealed again under the primary provider.
func (s *Store) openKeys(ctx context.Context, keys Keys) error {
	var sealed []byte
	err := s.reader.QueryRowContext(ctx, "SELECT sealed FROM keyring WHERE id = 1").Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: the store keys are missing", ErrNotStore)
	}
	if err != nil {
		return fmt.Errorf("read store keys: %w", err)
	}
	keyring, err := crypto.OpenKeyring(ctx, sealed, keys.Provider, keys.Fallback)
	if err != nil {
		return err
	}
	if keyring.Resealed() {
		if _, err := s.writer.ExecContext(ctx,
			"UPDATE keyring SET sealed = ?, updated_at = ? WHERE id = 1",
			keyring.Sealed(), nowMillis()); err != nil {
			return fmt.Errorf("store resealed keys: %w", err)
		}
	}
	s.keys = keyring
	return nil
}

// openPools opens the writer and reader connection pools on path.
func openPools(path string) (*Store, error) {
	writer, err := sql.Open("sqlite", dsn(path, roleWriter))
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	reader, err := sql.Open("sqlite", dsn(path, roleReader))
	if err != nil {
		_ = writer.Close()
		return nil, err
	}
	reader.SetMaxOpenConns(maxReaders)
	reader.SetMaxIdleConns(maxReaders)
	return &Store{path: path, writer: writer, reader: reader}, nil
}

// connRole is what a connection is for, which decides its settings.
type connRole int

const (
	roleWriter connRole = iota
	roleReader
	// roleProbe only reads the header of a file that may not be a store,
	// so it sets nothing that would change the file.
	roleProbe
)

// dsn builds the connection string for the driver: a file: URI, so that a
// path holding '?' or '#' is escaped rather than cut, with mode=rw so
// that SQLite never creates a database where none was expected (Create
// makes the file itself, with its mode). The pragmas run on every new
// connection, busy_timeout first.
func dsn(path string, role connRole) string {
	q := url.Values{}
	q.Set("mode", "rw")
	q.Add("_pragma", "busy_timeout("+strconv.FormatInt(busyTimeout.Milliseconds(), 10)+")")
	switch role {
	case roleProbe:
		q.Add("_pragma", "query_only(1)")
	case roleWriter, roleReader:
		// WAL lets readers work while a writer writes. The mode is stored
		// in the file, so the first connection sets it for every later
		// one.
		q.Add("_pragma", "journal_mode(WAL)")
		// FULL syncs the log at each commit: a generation that was
		// reported written survives a power loss. Writes are a few per
		// pass, so the cost does not matter.
		q.Add("_pragma", "synchronous(FULL)")
		q.Add("_pragma", "foreign_keys(ON)")
		q.Add("_pragma", "journal_size_limit("+strconv.Itoa(journalSizeLimit)+")")
		// Defensive mode refuses statements that can corrupt the file
		// (writable_schema and the like), which this package never uses.
		q.Set("_defensive", "1")
		if role == roleWriter {
			// Each transaction takes the write lock when it begins.
			q.Set("_txlock", "immediate")
		} else {
			q.Add("_pragma", "query_only(1)")
		}
	}
	u := url.URL{Scheme: "file", OmitHost: true, Path: filepath.ToSlash(path), RawQuery: q.Encode()}
	return u.String()
}

// Close closes the store. Pending reads and writes finish first.
func (s *Store) Close() error {
	return errors.Join(s.writer.Close(), s.reader.Close())
}

// Path returns the absolute path of the database file.
func (s *Store) Path() string {
	return s.path
}

// rollback ends a transaction that was not committed. Deferred right
// after BeginTx, it guarantees that no return path, error or panic leaves
// a transaction open; after a commit it does nothing.
func rollback(tx *sql.Tx) {
	// After Commit, Rollback returns sql.ErrTxDone; after a failure the
	// caller already has the error that matters.
	_ = tx.Rollback()
}

// nowMillis is the current time in Unix milliseconds.
func nowMillis() int64 {
	return time.Now().UnixMilli()
}

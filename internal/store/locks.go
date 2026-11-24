// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"
)

// Lock is a row of the locks table: who holds the lock on a target. The
// store only keeps the rows; deciding when a lock is stale belongs to the
// package that takes locks.
type Lock struct {
	// Target is the locked target's name. There is at most one lock per
	// target, and the target need not exist in the targets table.
	Target string
	// ID identifies this lock ("lock-<uuid>"), so that its holder releases
	// only its own lock.
	ID string
	// User is the operating-system user of the holder.
	User string
	// Hostname and PID say where the holder runs, which lets a lock whose
	// process is gone be recognised on the same host.
	Hostname string
	PID      int
	// Command is what the holder is doing, for example "discover".
	Command string
	// EngineVersion is the version of the holder's engine.
	EngineVersion string
	// AcquiredAt is when the lock was taken. It is stored to the
	// millisecond.
	AcquiredAt time.Time
	// ProcStart, BootID and PIDNamespace identify the holder's process
	// beyond its ID: its start time in clock ticks since boot, a digest of
	// the boot it runs in, and its PID namespace. They are zero or empty
	// when the holder could not read them, and in locks written before
	// they were recorded.
	ProcStart    uint64
	BootID       string
	PIDNamespace string
	// OSLocked says the holder holds an operating system lock on a file
	// beside the store for as long as it holds this lock, which another
	// process on the same kernel can test. False in locks written before
	// the holder took one.
	OSLocked bool
}

// HasIdentity reports whether the lock records the holder's process
// incarnation completely.
func (l Lock) HasIdentity() bool {
	return l.ProcStart > 0 && l.BootID != "" && l.PIDNamespace != ""
}

// osLockedArg is the value of the os_locked column.
func (l Lock) osLockedArg() any {
	if l.OSLocked {
		return 1
	}
	return nil
}

// identityArgs returns the values of the identity columns, NULL for the
// ones not recorded.
func (l Lock) identityArgs() (procStart, bootID, pidNS any) {
	if l.ProcStart > 0 && l.ProcStart <= math.MaxInt64 {
		procStart = int64(l.ProcStart)
	}
	if l.BootID != "" {
		bootID = l.BootID
	}
	if l.PIDNamespace != "" {
		pidNS = l.PIDNamespace
	}
	return procStart, bootID, pidNS
}

// prepare checks a lock before it is written and normalises its time.
func (l *Lock) prepare() error {
	switch {
	case l.Target == "":
		return fmt.Errorf("%w: lock target is empty", ErrInvalid)
	case l.ID == "":
		return fmt.Errorf("%w: lock ID is empty", ErrInvalid)
	case l.Hostname == "":
		return fmt.Errorf("%w: lock %s has no hostname", ErrInvalid, l.ID)
	case l.Command == "":
		return fmt.Errorf("%w: lock %s has no command", ErrInvalid, l.ID)
	case l.AcquiredAt.IsZero():
		return fmt.Errorf("%w: lock %s has no acquisition time", ErrInvalid, l.ID)
	}
	l.AcquiredAt = time.UnixMilli(l.AcquiredAt.UnixMilli()).UTC()
	return nil
}

const lockColumns = "target, id, holder, hostname, pid, command, engine_version, acquired_at, proc_start, boot_id, pid_ns, os_locked"

func scanLock(sc scanner) (Lock, error) {
	var (
		l        Lock
		acquired int64
		start    sql.NullInt64
		bootID   sql.NullString
		pidNS    sql.NullString
		osLocked sql.NullInt64
	)
	if err := sc.Scan(&l.Target, &l.ID, &l.User, &l.Hostname, &l.PID, &l.Command,
		&l.EngineVersion, &acquired, &start, &bootID, &pidNS, &osLocked); err != nil {
		return Lock{}, err
	}
	if start.Valid && start.Int64 > 0 {
		l.ProcStart = uint64(start.Int64)
	}
	l.BootID = bootID.String
	l.PIDNamespace = pidNS.String
	l.OSLocked = osLocked.Int64 == 1
	l.AcquiredAt = time.UnixMilli(acquired).UTC()
	return l, nil
}

// TryLock takes the lock on l.Target if nobody holds it, and reports
// whether it did. When the target is already locked, TryLock changes
// nothing and returns the current lock with acquired false. The check and
// the insert happen in one write transaction, so of any number of callers,
// in this process or others, racing for a free lock exactly one acquires
// it. TryLock never waits for the lock's holder.
func (s *Store) TryLock(ctx context.Context, l Lock) (current Lock, acquired bool, err error) {
	if err := l.prepare(); err != nil {
		return Lock{}, false, fmt.Errorf("lock %s: %w", l.Target, err)
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return Lock{}, false, fmt.Errorf("lock %s: begin: %w", l.Target, err)
	}
	defer rollback(tx)
	start, bootID, pidNS := l.identityArgs()
	res, err := tx.ExecContext(ctx, `INSERT INTO locks
		(target, id, holder, hostname, pid, command, engine_version, acquired_at,
		 proc_start, boot_id, pid_ns, os_locked)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (target) DO NOTHING`,
		l.Target, l.ID, l.User, l.Hostname, l.PID, l.Command, l.EngineVersion, l.AcquiredAt.UnixMilli(),
		start, bootID, pidNS, l.osLockedArg())
	if err != nil {
		return Lock{}, false, fmt.Errorf("lock %s: %w", l.Target, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Lock{}, false, fmt.Errorf("lock %s: %w", l.Target, err)
	}
	if n == 1 {
		if err := tx.Commit(); err != nil {
			return Lock{}, false, fmt.Errorf("lock %s: commit: %w", l.Target, err)
		}
		return l, true, nil
	}
	// The insert changed nothing, so the row that blocked it is still
	// there: this transaction holds the write lock.
	current, err = scanLock(tx.QueryRowContext(ctx, "SELECT "+lockColumns+" FROM locks WHERE target = ?", l.Target))
	if err != nil {
		return Lock{}, false, fmt.Errorf("lock %s: read holder: %w", l.Target, err)
	}
	return current, false, nil
}

// TakeOverLock replaces the lock on l.Target with l, but only if the lock
// there is still the one with ID previousID, and reports whether it did.
// The comparison and the update are one statement, so when several callers
// find the same lock stale and try to take it over, exactly one succeeds
// and the others get false.
func (s *Store) TakeOverLock(ctx context.Context, previousID string, l Lock) (bool, error) {
	if err := l.prepare(); err != nil {
		return false, fmt.Errorf("take over lock %s: %w", l.Target, err)
	}
	start, bootID, pidNS := l.identityArgs()
	res, err := s.writer.ExecContext(ctx, `UPDATE locks SET
		id = ?, holder = ?, hostname = ?, pid = ?, command = ?, engine_version = ?, acquired_at = ?,
		proc_start = ?, boot_id = ?, pid_ns = ?, os_locked = ?
		WHERE target = ? AND id = ?`,
		l.ID, l.User, l.Hostname, l.PID, l.Command, l.EngineVersion, l.AcquiredAt.UnixMilli(),
		start, bootID, pidNS, l.osLockedArg(), l.Target, previousID)
	if err != nil {
		return false, fmt.Errorf("take over lock %s: %w", l.Target, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("take over lock %s: %w", l.Target, err)
	}
	return n == 1, nil
}

// ReleaseLock deletes the lock on target if it is the one with ID id, and
// reports whether it did. A lock that was removed or replaced in the
// meantime (force-unlocked and taken again) is left alone.
func (s *Store) ReleaseLock(ctx context.Context, target, id string) (bool, error) {
	res, err := s.writer.ExecContext(ctx, "DELETE FROM locks WHERE target = ? AND id = ?", target, id)
	if err != nil {
		return false, fmt.Errorf("release lock %s: %w", target, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("release lock %s: %w", target, err)
	}
	return n == 1, nil
}

// RemoveLock deletes the lock on target whoever holds it and returns the
// lock it removed, or an error wrapping ErrNotFound when the target is not
// locked.
func (s *Store) RemoveLock(ctx context.Context, target string) (Lock, error) {
	l, err := scanLock(s.writer.QueryRowContext(ctx,
		"DELETE FROM locks WHERE target = ? RETURNING "+lockColumns, target))
	if errors.Is(err, sql.ErrNoRows) {
		return Lock{}, fmt.Errorf("lock on %s: %w", target, ErrNotFound)
	}
	if err != nil {
		return Lock{}, fmt.Errorf("remove lock %s: %w", target, err)
	}
	return l, nil
}

// LockHolder returns the lock on target, or an error wrapping ErrNotFound
// when the target is not locked.
func (s *Store) LockHolder(ctx context.Context, target string) (Lock, error) {
	l, err := scanLock(s.reader.QueryRowContext(ctx,
		"SELECT "+lockColumns+" FROM locks WHERE target = ?", target))
	if errors.Is(err, sql.ErrNoRows) {
		return Lock{}, fmt.Errorf("lock on %s: %w", target, ErrNotFound)
	}
	if err != nil {
		return Lock{}, fmt.Errorf("lock on %s: %w", target, err)
	}
	return l, nil
}

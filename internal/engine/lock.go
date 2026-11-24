// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Holder describes who holds a target's lock.
type Holder struct {
	// ID identifies the lock.
	ID string
	// User, Hostname and PID name the process that holds it.
	User     string
	Hostname string
	PID      int
	// Command is the command that took it, for example "discover".
	Command string
	// EngineVersion is the version of the engine that took it.
	EngineVersion string
	// AcquiredAt is when it was taken.
	AcquiredAt time.Time
}

// Lock is a held per-target lock.
type Lock interface {
	// Holder describes the lock.
	Holder() Holder
	// Release releases it.
	Release(ctx context.Context) error
}

// Locker hands out per-target locks: one writer per target, across every
// process that uses the same store.
type Locker interface {
	// Acquire takes the lock of target for command. It fails at once,
	// without waiting, when another holder has it; the error then matches
	// ErrLockHeld and is a *LockHeldError.
	Acquire(ctx context.Context, target, command string) (Lock, error)
	// ForceUnlock releases the lock of target whoever holds it, and
	// returns who held it. The error matches ErrNotLocked when there was
	// no lock.
	ForceUnlock(ctx context.Context, target string) (Holder, error)
}

// Lock errors. A Locker returns errors that match them, so the engine and
// its callers need not know which implementation is in use.
var (
	// ErrLockHeld means another holder has the target's lock.
	ErrLockHeld = errors.New("target is locked")
	// ErrNotLocked means the target has no lock to release.
	ErrNotLocked = errors.New("target is not locked")
)

// LockHeldError reports a lock held by someone else. It matches
// ErrLockHeld.
type LockHeldError struct {
	Target string
	Holder Holder
	// OtherPIDNamespace is set when the holder is on this host but in
	// another PID namespace, so it cannot be told whether it still runs.
	OtherPIDNamespace bool
}

func (e *LockHeldError) Error() string {
	h := e.Holder
	msg := fmt.Sprintf("%s is locked by %s@%s (pid %d, %s, since %s)",
		e.Target, h.User, h.Hostname, h.PID, h.Command, h.AcquiredAt.UTC().Format(time.RFC3339))
	if e.OtherPIDNamespace {
		msg += ", in another PID namespace, so it cannot be told whether it is still running"
	}
	return msg
}

// Is makes errors.Is(err, ErrLockHeld) true.
func (e *LockHeldError) Is(target error) bool {
	return target == ErrLockHeld
}

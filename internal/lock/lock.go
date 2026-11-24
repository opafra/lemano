// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lock

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/user"
	"sync"
	"time"

	"uuid"

	"github.com/opafra/lemano/internal/store"
)

// maxAttempts bounds how often Acquire retries when the lock changes
// hands between its steps (a holder released it, or another process took
// over the same stale lock first). Each retry is a short transaction, so
// the bound only guards against a pathological loop.
const maxAttempts = 5

// Holder describes who holds a target's lock.
type Holder struct {
	// ID identifies the lock ("lock-<uuid>").
	ID string
	// User is the operating-system user name of the holder.
	User     string
	Hostname string
	PID      int
	// Command is what the holder is doing, for example "discover".
	Command       string
	EngineVersion string
	AcquiredAt    time.Time
}

// String describes the holder for messages: "alice@laptop (pid 4242)
// running discover since 2026-11-04T09:12:31Z".
func (h Holder) String() string {
	return fmt.Sprintf("%s@%s (pid %d) running %s since %s",
		h.User, h.Hostname, h.PID, h.Command, h.AcquiredAt.UTC().Format(time.RFC3339))
}

// Lock is a held lock. Release frees it; releasing twice is a no-op.
type Lock interface {
	// Holder returns the record of this lock, as stored.
	Holder() Holder
	// Release frees the lock. It deletes the lock's row only if the row
	// still belongs to this lock: one that was force-unlocked and taken
	// again by someone else is left alone. Release is safe for concurrent
	// use. Pass a context that outlives the command's own cancellation (for
	// example context.WithoutCancel), or an interrupted command leaves its
	// lock behind.
	Release(ctx context.Context) error
}

// Locker takes and frees per-target locks.
type Locker interface {
	// Acquire takes target's lock for command, or fails at once (it never
	// waits) with an error that wraps ErrHeld and is a *HeldError naming
	// the holder. A stale lock (its process is gone and it was taken on
	// this host) is taken over, and the takeover is logged.
	Acquire(ctx context.Context, target, command string) (Lock, error)
	// ForceUnlock frees target's lock whoever holds it and returns the
	// holder it removed, or an error wrapping ErrNotLocked.
	ForceUnlock(ctx context.Context, target string) (Holder, error)
}

// Errors returned by this package, to be tested with errors.Is.
var (
	// ErrHeld means that another holder has the target's lock. Acquire's
	// error is a *HeldError, which names the holder.
	ErrHeld = errors.New("target is locked by another holder")

	// ErrNotLocked means that the target has no lock to free.
	ErrNotLocked = errors.New("target is not locked")
)

// HeldError is returned by Acquire when another holder has the lock.
type HeldError struct {
	Target string
	Holder Holder
	// OtherPIDNamespace is set when the holder is on this host but in
	// another PID namespace, where this process cannot tell whether it is
	// still running, so the lock is never taken over.
	OtherPIDNamespace bool
}

func (e *HeldError) Error() string {
	msg := fmt.Sprintf("target %q is locked by %s (lock %s)", e.Target, e.Holder, e.Holder.ID)
	if e.OtherPIDNamespace {
		msg += ": the holder runs in another PID namespace, so it cannot be told whether it is still running"
	}
	return msg
}

// Is makes errors.Is(err, ErrHeld) true.
func (e *HeldError) Is(target error) bool {
	return target == ErrHeld
}

// Options configures a Locker. The zero value is usable.
type Options struct {
	// Logger receives the warning logged when a stale lock is taken over
	// and when a lock is force-unlocked. The default discards everything.
	Logger *slog.Logger
	// EngineVersion is recorded in the locks this Locker takes.
	EngineVersion string
	// Hostname overrides os.Hostname as the name recorded in locks and
	// compared with a holder's to decide whether a lock was taken on this
	// host. Set it where the system's host name is not stable.
	Hostname string
	// User overrides the name of the current operating-system user.
	User string
}

// locker is the Locker backed by the store's locks table.
type locker struct {
	store         *store.Store
	logger        *slog.Logger
	engineVersion string
	hostname      string
	user          string

	// pid, self and holderState are fields so that tests can stand in for
	// other processes; New sets the real ones.
	pid         int
	self        identity
	holderState func(h store.Lock, self identity) verdict
}

// identity is what tells one process from another that was given the same
// process ID: its start time in clock ticks since boot, a digest of the
// boot it runs in, and its PID namespace. The zero value means it is
// unknown, as on systems without /proc.
type identity struct {
	procStart uint64
	bootID    string
	pidNS     string
}

func (i identity) known() bool {
	return i.procStart > 0 && i.bootID != "" && i.pidNS != ""
}

// verdict is what the lock package concludes about a lock's holder.
type verdict int

const (
	// holderAlive covers every case where the holder may still run,
	// including those where nothing can be told.
	holderAlive verdict = iota
	// holderGone means the holder certainly no longer runs.
	holderGone
	// holderElsewhere means the holder is on this host but in another PID
	// namespace, so its process ID means nothing here.
	holderElsewhere
)

// New returns a Locker backed by the store's locks table.
func New(s *store.Store, opts Options) Locker {
	return newLocker(s, opts)
}

func newLocker(s *store.Store, opts Options) *locker {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &locker{
		store:         s,
		logger:        logger,
		engineVersion: opts.EngineVersion,
		hostname:      opts.Hostname,
		user:          opts.User,
		pid:           os.Getpid(),
		self:          selfIdentity(),
		holderState:   holderState,
	}
}

// Acquire implements Locker.
func (l *locker) Acquire(ctx context.Context, target, command string) (Lock, error) {
	if target == "" || command == "" {
		return nil, errors.New("acquire lock: a target and a command are required")
	}
	host, err := l.host()
	if err != nil {
		return nil, fmt.Errorf("acquire lock on %s: %w", target, err)
	}
	mine := store.Lock{
		Target:        target,
		ID:            "lock-" + uuid.NewV7().String(),
		User:          l.currentUser(),
		Hostname:      host,
		PID:           l.pid,
		Command:       command,
		EngineVersion: l.engineVersion,
		AcquiredAt:    time.Now(),
	}
	if l.self.known() {
		mine.ProcStart, mine.BootID, mine.PIDNamespace = l.self.procStart, l.self.bootID, l.self.pidNS
	}

	var (
		current   store.Lock
		elsewhere bool
	)
	for range maxAttempts {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("acquire lock on %s: %w", target, err)
		}
		var acquired bool
		current, acquired, err = l.store.TryLock(ctx, mine)
		if err != nil {
			return nil, fmt.Errorf("acquire lock on %s: %w", target, err)
		}
		if acquired {
			return &held{store: l.store, target: target, holder: toHolder(current)}, nil
		}
		if current.Hostname != host {
			break
		}
		if state := l.holderState(current, l.self); state != holderGone {
			elsewhere = state == holderElsewhere
			break
		}
		elsewhere = false
		// The holder is certainly gone. The takeover compares the ID, so if
		// someone else took the same stale lock over first, this one fails
		// and the loop looks at the new holder.
		took, err := l.store.TakeOverLock(ctx, current.ID, mine)
		if err != nil {
			return nil, fmt.Errorf("acquire lock on %s: %w", target, err)
		}
		if took {
			l.logger.Warn("took over a stale lock",
				"target", target,
				"previous_lock", current.ID,
				"previous_user", current.User,
				"previous_host", current.Hostname,
				"previous_pid", current.PID,
				"previous_command", current.Command,
				"previous_acquired_at", current.AcquiredAt,
				"lock", mine.ID,
				"command", command)
			return &held{store: l.store, target: target, holder: toHolder(mine)}, nil
		}
	}
	return nil, &HeldError{Target: target, Holder: toHolder(current), OtherPIDNamespace: elsewhere}
}

// ForceUnlock implements Locker.
func (l *locker) ForceUnlock(ctx context.Context, target string) (Holder, error) {
	removed, err := l.store.RemoveLock(ctx, target)
	if errors.Is(err, store.ErrNotFound) {
		return Holder{}, fmt.Errorf("force-unlock %s: %w", target, ErrNotLocked)
	}
	if err != nil {
		return Holder{}, fmt.Errorf("force-unlock %s: %w", target, err)
	}
	holder := toHolder(removed)
	l.logger.Warn("force-unlocked a target",
		"target", target,
		"removed_lock", holder.ID,
		"removed_user", holder.User,
		"removed_host", holder.Hostname,
		"removed_pid", holder.PID,
		"removed_command", holder.Command,
		"removed_acquired_at", holder.AcquiredAt)
	return holder, nil
}

// host returns the host name this Locker records and compares.
func (l *locker) host() (string, error) {
	if l.hostname != "" {
		return l.hostname, nil
	}
	name, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("read host name: %w", err)
	}
	if name == "" {
		// Two hosts with an empty name would look like one host.
		return "", errors.New("read host name: the host name is empty")
	}
	return name, nil
}

// currentUser returns the user name to record. It is informational, so a
// failure to look it up is not an error.
func (l *locker) currentUser() string {
	if l.user != "" {
		return l.user
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	for _, name := range []string{"USER", "LOGNAME"} {
		if v := os.Getenv(name); v != "" {
			return v
		}
	}
	return "unknown"
}

func toHolder(l store.Lock) Holder {
	return Holder{
		ID:            l.ID,
		User:          l.User,
		Hostname:      l.Hostname,
		PID:           l.PID,
		Command:       l.Command,
		EngineVersion: l.EngineVersion,
		AcquiredAt:    l.AcquiredAt,
	}
}

// held is a lock this process holds.
type held struct {
	store  *store.Store
	target string
	holder Holder

	mu       sync.Mutex
	released bool
}

// Holder implements Lock.
func (h *held) Holder() Holder {
	return h.holder
}

// Release implements Lock.
func (h *held) Release(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.released {
		return nil
	}
	// Whether the row was still ours does not matter to the caller: either
	// way the lock is no longer held.
	if _, err := h.store.ReleaseLock(ctx, h.target, h.holder.ID); err != nil {
		return fmt.Errorf("release lock on %s: %w", h.target, err)
	}
	h.released = true
	return nil
}

var _ Locker = (*locker)(nil)

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package lock gives each target one writer at a time. Any command that
// writes for a target (discover, revert, baseline, rekey,
// confirm-identity, end-trial) takes the target's lock first with
// [Locker.Acquire] and frees it with [Lock.Release] when it is done.
//
// # Behaviour
//
// A lock is a row in the store's locks table, taken inside one write
// transaction, so two processes racing for a free lock cannot both win.
// The row records the holder: user, host name, process ID, command, engine
// version and start time. Acquire never waits: when another holder has the
// lock it fails at once with a [*HeldError] that names the holder. Locks on
// different targets never block each other.
//
// # Stale locks
//
// A process that is killed, or a machine that loses power, leaves its lock
// behind. Acquire takes such a lock over, and logs the takeover at warning
// level, only when it can be certain that the holder is gone: the lock was
// taken on this host (same host name) and its holder no longer holds it.
// A lock from another host, or held by a holder that still lives, is never
// taken over; only [Locker.ForceUnlock] frees it. Where the package cannot
// tell, it assumes the holder is alive.
//
// The proof of life is an operating system lock (flock) on a file of its
// own for each target, in a folder beside the store's file, never on the
// store's file itself. A holder takes it before the row and keeps it for
// as long as it holds the row; the kernel drops it when the holder ends,
// however it ends. A process that finds a row whose holder took the lock
// tries it without waiting: if it gets it, the holder is gone, whatever
// its process ID or container; if not, the holder is alive. This is what
// frees the lock of a holder in another PID namespace, such as a container
// that was restarted. Release drops the system lock before it deletes the
// row, so a row left behind by a failed delete is taken over like a
// crashed holder's.
//
// A row whose holder took no such lock (written by an older version, or
// where the lock could not be taken) is judged by the holder's process:
// "no longer exists" is more than a failed kill(pid, 0). A zombie (exited
// but not yet reaped) counts as gone. On Linux the lock also records the
// holder's exact start time, a digest of the boot and its PID namespace,
// so a different process that was given the holder's process ID, even a
// moment later, is not mistaken for it; a lock of another boot is gone. A
// lock of another PID namespace is not taken over by this rule, since its
// process ID means nothing here. A lock written without these values is
// judged by its acquisition time: a process that started well after it is
// not the holder.
//
// # Limits
//
// The lock does not expire and is not refreshed: a holder that hangs
// keeps it until someone force-unlocks. The system lock is seen by the
// processes of one kernel that share the store's folder, in any PID
// namespace or container; it does not reach another machine, and a
// network file system may not honour it. A host name shared by two
// machines defeats the same-host test; a store file is meant to be used
// from one machine. Outside Unix there is no system lock, and outside
// Linux only the existence of the process is tested.
package lock

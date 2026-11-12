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
// taken on this host (same host name) and its process no longer exists.
// A lock from another host, or held by a process that still exists, is
// never taken over; only [Locker.ForceUnlock] frees it. Where the package
// cannot tell whether a process exists, it assumes the process is alive.
//
// "No longer exists" is more than a failed kill(pid, 0). A zombie (exited
// but not yet reaped) counts as gone. On Linux a process that started
// after the lock was taken cannot be the holder, so a process ID that the
// system has given to an unrelated process since (after a reboot, or when
// the numbers wrap) does not keep a dead holder's lock alive; the process
// start time is read from /proc, and the comparison is skipped whenever
// /proc does not agree with this process's own clock reading.
//
// # Limits
//
// The lock does not expire and is not refreshed: a holder that hangs
// keeps it until someone force-unlocks. A host name shared by two
// machines, or a process ID seen from another PID namespace (two
// containers that share the store file and a host name), defeats the
// same-host test; a store file is meant to be used from one machine.
package lock

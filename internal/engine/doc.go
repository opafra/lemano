// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package engine orchestrates Lemano's work: it runs discovery passes on
// targets, decides what each pass means, records it in the store, and
// answers questions about the recorded history (targets, history, diff,
// verify). It speaks the types of package api/v1alpha1, which the client
// hands to the command-line tool.
//
// # A discovery pass
//
// For each target, [Engine.Discover] takes the target's lock (one writer
// per target), opens a session through the connector (host keys pinned),
// runs the identity script under sudo -n, falling back to the login user,
// builds the discovery document from the record stream and validates it
// against its JSON Schema. Then it decides:
//
//   - a stream that was cut off, timed out or does not validate records a
//     partial pass and no generation;
//   - a changed machine identity raises the IdentityChanged condition on
//     the target and writes no generation until the operator confirms it
//     ([Engine.ConfirmIdentity]), which gives the target a new targetUid;
//     the next pass then records the new identity as a generation that
//     carries it;
//   - otherwise, when a counted fact differs from the latest generation,
//     or the target has none, a new generation is written; when nothing
//     counted changed, none is.
//
// Every generation carries the targetUid of the target's current life, a
// version 7 UUID set at the first discovery, so history and diff show
// where a reinstalled or replaced machine begins.
//
// The volatile facts (boot identity, uptime) are kept with the pass, never
// in a generation. A boot identity that differs from the previous pass's
// marks the pass rebooted. Every pass is recorded, whether it changed
// something, nothing, could not reach the host, or read only part of it.
//
// Targets are read in parallel by a bounded pool of workers; a failure on
// one target never stops the others.
//
// # Locks
//
// The engine consumes per-target locks through the [Locker] interface and
// knows them only by the errors [ErrLockHeld] and [ErrNotLocked].
//
// # Secrets
//
// Logs carry target names, pass IDs, kinds, results and errors. They never
// carry key material, credentials, script output or the raw machine or
// boot IDs, which never reach the engine in the first place.
package engine

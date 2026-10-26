// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package store keeps Lemano's local state in one SQLite file: the
// targets, their generations, the object records and encrypted blobs the
// generations refer to, the log of discovery passes, each target's
// baseline, and the per-target locks.
//
// # Opening
//
// [Create] makes a new store with random store keys sealed under the
// operator's provider key (package crypto); [Open] opens an existing one
// and derives the provider key once. The directory is created with mode
// 0700 and the database with mode 0600.
//
// The schema is versioned with SQLite's PRAGMA user_version. Migrations
// are numbered SQL files embedded in the binary, applied in order, inside
// one transaction, when a store is opened; they only move forward. A store
// written by a newer version of Lemano is refused ([ErrNewerSchema]), and
// a file that is not a Lemano store is recognised by its SQLite
// application ID and refused ([ErrNotStore]).
//
// # Records
//
// A [Generation] is written exactly as its format defines it: canonical
// JSON (RFC 8785), hashed with SHA-256 over every field except hash and
// signatures, and chained to its parent by the parent's hash.
// [Store.AppendGeneration] numbers and chains it inside the write
// transaction. The document is the only source of truth; the other columns
// of its row are copies for listing, which [Store.Verify] checks. Each
// generation names the life of its target it belongs to (targetUid, a
// UUID); the target's current one is kept on its row in the targets
// table.
//
// Object records are stored once under the SHA-256 of their canonical
// JSON. Blobs, the content of files, are encrypted by package crypto with
// a data key of their own and stored under the keyed hash of their
// plaintext, so identical content is stored once and its hash reveals
// nothing without the store keys. An object record refers to a blob with
// a member {"ref": "blob:hmac-sha256:<hex>"}.
//
// Every discovery pass is logged as a [Pass], whether or not it wrote a
// generation, with what blind windows are later computed from.
//
// A target's [Baseline] is the generation its operator accepted as the
// reference to compare with: a pointer to it by number and hash, never a
// copy. [Store.SetBaseline] checks that the generation exists with that
// hash.
//
// The store records what it is given. Deciding whether a pass deserves a
// new generation, whether a host rebooted, or whether its identity
// changed is the engine's business.
//
// # Locks
//
// The locks table holds at most one [Lock] per target name. [Store.TryLock]
// takes a free lock in one write transaction; [Store.TakeOverLock] and
// [Store.ReleaseLock] change a lock only while it still has the ID the
// caller expects, so the holder of a replaced lock cannot free its
// successor's. The store only keeps the rows: when a lock is stale is
// decided by package lock.
//
// # Integrity
//
// [Store.Verify] walks a target's chain from generation 0 and reports the
// first break: a missing generation, a document that does not match its
// hash, a parent hash that does not match, or a missing object record or
// blob. Reads check each record they return against its hash and fail
// with [ErrCorrupt] rather than return altered data.
//
// The hash chain detects any change to a generation that has a successor.
// The latest generation can be rewritten together with its hash by anyone
// who can write the file; signatures, a later addition, close that gap.
//
// # Concurrency
//
// The database runs in write-ahead-log mode: readers proceed while a
// writer writes, in this process or another. Writes go through a single
// connection and each transaction takes the write lock when it begins
// (BEGIN IMMEDIATE), so writers queue rather than fail half-way. A
// statement waits up to ten seconds for a lock held by another process.
//
// # Secrets
//
// File content is stored only encrypted, and the store keys only sealed
// under the provider key. What is stored in the clear is what records
// hold by design: target names, facts, credential references and keyed
// hashes. Errors never include key material or blob content.
package store

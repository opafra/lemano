-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 1.
--
-- Conventions: times are Unix milliseconds in UTC; hashes are written as
-- records write them, "sha256:<hex>" for generations and objects and
-- "hmac-sha256:<hex>" for blobs; JSON columns hold JSON text. Tables are
-- STRICT, so SQLite refuses a value of the wrong type instead of
-- converting it.

-- Marks the file as a Lemano store ("LMNO"), so that Open refuses any
-- other SQLite database.
PRAGMA application_id = 1280134735;

-- The store keys, sealed under the provider key by the crypto package.
-- One row. Without it the blobs cannot be opened, so a backup of the
-- database carries it.
CREATE TABLE keyring (
    id         INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    sealed     BLOB    NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

-- Targets as last loaded from their files, which stay the source, and the
-- identity the engine has seen. spec holds credential references, never
-- credentials. target_uid names the target's current life: set at its
-- first discovery, replaced when a new machine identity is confirmed.
CREATE TABLE targets (
    name            TEXT    NOT NULL PRIMARY KEY,
    spec            TEXT    NOT NULL CHECK (json_valid(spec)),
    machine_app_id  TEXT,
    host_key_sha256 TEXT,
    target_uid      TEXT,
    conditions      TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(conditions)),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
) STRICT;

-- One row per generation. document is the canonical JSON of the
-- generation and the only source of truth; the other columns are copies
-- of its fields for listing and lookup, and verification checks that they
-- agree with it.
CREATE TABLE generations (
    target       TEXT    NOT NULL REFERENCES targets (name),
    seq          INTEGER NOT NULL CHECK (seq >= 0),
    hash         TEXT    NOT NULL UNIQUE,
    parent_hash  TEXT,
    created_at   INTEGER NOT NULL,
    trigger_type TEXT    NOT NULL,
    status       TEXT    NOT NULL,
    pass_id      TEXT,
    document     TEXT    NOT NULL,
    PRIMARY KEY (target, seq),
    CHECK ((seq = 0) = (parent_hash IS NULL))
) STRICT;

-- Object records by the hash of their canonical JSON, each stored once
-- however many generations list it.
CREATE TABLE objects (
    hash     TEXT NOT NULL PRIMARY KEY,
    document TEXT NOT NULL
) STRICT;

-- Content, encrypted by the crypto package and addressed by the keyed
-- hash of its plaintext, so identical content is stored once. size is
-- the plaintext's length, which the ciphertext's length reveals anyway.
CREATE TABLE blobs (
    hash   TEXT    NOT NULL PRIMARY KEY,
    size   INTEGER NOT NULL CHECK (size >= 0),
    sealed BLOB    NOT NULL
) STRICT;

-- Every discovery pass, including those that changed nothing or could not
-- reach the host. generation is the generation the pass wrote, if any.
-- privilege is what the script ran as (root, or the login user when sudo
-- was not permitted); a pass that never ran the script has none.
-- boot_app_id and uptime_seconds are the volatile facts, kept here rather
-- than in generations.
CREATE TABLE passes (
    id             TEXT    NOT NULL PRIMARY KEY,
    target         TEXT    NOT NULL REFERENCES targets (name),
    run            TEXT,
    started_at     INTEGER NOT NULL,
    duration_ms    INTEGER NOT NULL CHECK (duration_ms >= 0),
    result         TEXT    NOT NULL CHECK (result IN ('changed', 'unchanged', 'unreachable', 'partial')),
    rebooted       INTEGER NOT NULL DEFAULT 0 CHECK (rebooted IN (0, 1)),
    privilege      TEXT    CHECK (privilege IN ('root', 'user')),
    generation     INTEGER,
    boot_app_id    TEXT,
    uptime_seconds INTEGER CHECK (uptime_seconds >= 0),
    kinds_failed   TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(kinds_failed)),
    errors         TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(errors)),
    FOREIGN KEY (target, generation) REFERENCES generations (target, seq)
) STRICT;

-- History with passes and blind windows read a target's passes in time
-- order.
CREATE INDEX passes_by_target_time ON passes (target, started_at);

-- The lock that keeps one writer per target. No foreign key: a lock is
-- taken before a target's first pass records it. holder is the user name,
-- hostname and pid let a stale lock on the same host be recognised.
CREATE TABLE locks (
    target         TEXT    NOT NULL PRIMARY KEY,
    id             TEXT    NOT NULL,
    holder         TEXT    NOT NULL,
    hostname       TEXT    NOT NULL,
    pid            INTEGER NOT NULL,
    command        TEXT    NOT NULL,
    engine_version TEXT    NOT NULL,
    acquired_at    INTEGER NOT NULL
) STRICT;

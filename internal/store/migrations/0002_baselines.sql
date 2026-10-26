-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 2: a baseline per target.
--
-- A baseline is the generation the operator accepted as a target's
-- reference. It points to that generation, by number and hash, and copies
-- nothing: the generation stays the only record of what was observed.
-- hash is the generation's hash, so a pointer that no longer matches its
-- generation is noticed. set_by is the user who set it, when known.
CREATE TABLE baselines (
    target TEXT    NOT NULL PRIMARY KEY REFERENCES targets (name),
    seq    INTEGER NOT NULL CHECK (seq >= 0),
    hash   TEXT    NOT NULL,
    set_at INTEGER NOT NULL,
    set_by TEXT,
    FOREIGN KEY (target, seq) REFERENCES generations (target, seq)
) STRICT;

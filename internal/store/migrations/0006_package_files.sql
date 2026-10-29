-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 6: the package files' metadata.
--
-- A pass that does not run the package manager's full check compares the
-- metadata of the files packages own (size, times, inode, mode, owner)
-- with what the previous pass saw, and checks only the files that
-- differ. The table it compares with is kept per target, the latest only,
-- sealed under the store keys like everything else; it is never part of
-- a generation. full_check_at is when the full check last ran whole on
-- the target, the start of the schedule of the next one; first_check_seq
-- the generation the first full check wrote, whose findings are the
-- starting point rather than changes. A pass records
-- which check it ran. Older versions do not know these, and the version
-- number tells them the store is newer than they support.
CREATE TABLE package_files (
    target        TEXT    NOT NULL PRIMARY KEY REFERENCES targets (name) ON DELETE CASCADE,
    sealed        BLOB    NOT NULL,
    full_check_at INTEGER,
    first_check_seq INTEGER,
    updated_at    INTEGER NOT NULL
) STRICT;

ALTER TABLE passes ADD COLUMN package_check TEXT CHECK (package_check IN ('full', 'fast', 'off'));

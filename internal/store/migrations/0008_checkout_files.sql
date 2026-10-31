-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 8: the blob ids of the checkouts' tracked files.
--
-- The Checkout kind hashes a tracked file whose metadata differs from the
-- checkout's index, or that is not older than the index. A checkout that
-- was cloned and never refreshed leaves every file so: each would be
-- hashed on every pass. The step therefore prints, for each file it
-- hashed, the file's size, modification and change times and inode with
-- the blob id it computed, and gets them back on the next pass, which
-- hashes again only the files whose metadata changed. The table is kept
-- per target, the latest only, sealed under the store keys like
-- everything else; it is never part of a generation. Older versions do
-- not know it, and the version number tells them the store is newer than
-- they support.
CREATE TABLE checkout_files (
    target     TEXT    NOT NULL PRIMARY KEY REFERENCES targets (name) ON DELETE CASCADE,
    sealed     BLOB    NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

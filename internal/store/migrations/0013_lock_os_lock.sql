-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 13: whether a lock's holder also holds an operating
-- system lock.
--
-- A holder that takes a lock on a file beside the store, for as long as it
-- holds the row, proves it is alive to any process on the same kernel: the
-- system drops that lock when the holder ends, whatever happens to it.
-- os_locked says the holder did. Locks written before this version have
-- NULL and are judged by the process identity alone. Older versions do not
-- know the column, and the version number tells them the store is newer
-- than they support.
ALTER TABLE locks ADD COLUMN os_locked INTEGER;

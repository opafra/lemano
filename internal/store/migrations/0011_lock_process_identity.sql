-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 11: which process incarnation holds a lock.
--
-- proc_start is the holder's start time in clock ticks since boot, boot_id
-- a digest of the boot it runs in, and pid_ns the identity of its PID
-- namespace. Together they tell a holder that is gone from a new process
-- given the same process ID. Locks written before this version have NULL
-- in all three and are judged by their acquisition time alone. Older
-- versions do not know the columns, and the version number tells them the
-- store is newer than they support.
ALTER TABLE locks ADD COLUMN proc_start INTEGER;
ALTER TABLE locks ADD COLUMN boot_id TEXT;
ALTER TABLE locks ADD COLUMN pid_ns TEXT;

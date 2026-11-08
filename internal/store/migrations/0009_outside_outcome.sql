-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 9: how a run of another tool ended on the host.
--
-- The pass taken after a run records the run's outcome on the host: ok,
-- failed or unreachable. It is kept on the pass, not only in the
-- generation, because a run that changed nothing writes no generation and
-- history and the summary still have to show that it failed. Older
-- versions do not know the column, and the version number tells them the
-- store is newer than they support.
ALTER TABLE passes ADD COLUMN outside_outcome TEXT CHECK (outside_outcome IN ('ok', 'failed', 'unreachable'));

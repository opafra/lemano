-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 7: how long each step of a pass took.
--
-- A pass records the time each step of its inventory took (the facts and
-- each kind), in milliseconds, as a JSON object keyed by the step's kind,
-- so that the history shows where a pass spends its time. The times vary
-- from pass to pass and are never compared. Older versions do not know
-- the column, and the version number tells them the store is newer than
-- they support.
ALTER TABLE passes ADD COLUMN step_ms TEXT;

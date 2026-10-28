-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 5: runs of other tools.
--
-- A pass taken around a run of another tool (a configuration management
-- run, say) names that run and its phase, before or after it, so that
-- the pass after the run can tell whether the pass before it was the
-- run's own. Generations of trigger run carry a member that earlier
-- versions do not know; the version number tells them the store is
-- newer than they support.
ALTER TABLE passes ADD COLUMN outside_run TEXT;
ALTER TABLE passes ADD COLUMN outside_phase TEXT CHECK (outside_phase IN ('before', 'after'));

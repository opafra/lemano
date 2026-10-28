-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 5: runs of other tools.
--
-- A pass taken around a run of another tool (a configuration management
-- run, say) names that run and its phase, before or after it, so that
-- the pass after the run can tell whether the pass before it was the
-- run's own. It also keeps what history shows of the run when the pass
-- after it wrote no generation: the tool, the run's title, the unit of
-- its work and who ran it. Generations of trigger run carry a member that
-- earlier versions do not know; the version number tells them the store
-- is newer than they support.
ALTER TABLE passes ADD COLUMN outside_run TEXT;
ALTER TABLE passes ADD COLUMN outside_phase TEXT CHECK (outside_phase IN ('before', 'after'));
ALTER TABLE passes ADD COLUMN outside_tool TEXT;
ALTER TABLE passes ADD COLUMN outside_title TEXT;
ALTER TABLE passes ADD COLUMN outside_unit TEXT;
ALTER TABLE passes ADD COLUMN outside_by TEXT;

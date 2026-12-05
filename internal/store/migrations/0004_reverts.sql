-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: Apache-2.0

-- Schema version 4: reverts.
--
-- No table changes. Generations of trigger revert and trial carry members
-- that earlier versions do not know (source, trial, approval, and a
-- reason on each change), and an earlier version would take such a
-- generation for a corrupt one. The version number tells it instead that
-- the store is newer than it supports.
SELECT 1;

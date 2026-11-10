-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 10: the reason a pass did not read something.
--
-- No table changes. The errors of a pass carry a reason and may be marked
-- accepted, so that a pass with only accepted gaps is complete. An
-- earlier version would show such a pass as partial; the version number
-- tells it instead that the store is newer than it supports.
SELECT 1;

-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 12: objects accepted into a baseline from a later
-- generation.
--
-- A baseline points to one generation. An object accepted from another
-- generation seq points to that generation too: its accepted state is
-- its record there, or its absence when present is 0, and it replaces the
-- object's state in the baseline's own generation. Nothing is copied and
-- no generation is written. Moving the baseline as a whole deletes the
-- rows. An older version would compare with the baseline's generation
-- alone and show accepted changes again, so the version number tells it
-- that the store is newer than it supports.
CREATE TABLE baseline_objects (
    target  TEXT    NOT NULL REFERENCES baselines (target) ON DELETE CASCADE,
    object  TEXT    NOT NULL,
    seq     INTEGER NOT NULL CHECK (seq >= 0),
    present INTEGER NOT NULL CHECK (present IN (0, 1)),
    PRIMARY KEY (target, object),
    FOREIGN KEY (target, seq) REFERENCES generations (target, seq)
) STRICT;

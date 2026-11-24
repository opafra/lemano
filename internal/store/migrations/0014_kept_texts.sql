-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: AGPL-3.0-only

-- Schema version 14: the text of sensitive fields that a kind keeps.
--
-- A record holds the keyed hash of a command line, never the text. For a
-- field its kind keeps, the text is also stored here, encrypted as blobs
-- are, under the keyed hash that stands in its place in the record
-- (hash). The keyed hash is the encrypted value's authenticated label: a
-- sealed text copied to another row fails to open. Nothing else is
-- derived from the text. Rows are not part of any generation, record or
-- hash chain; a text is stored when a pass reads it, so a record from
-- before this version has its text once a pass has read it again. An
-- older version does not know the table, and the version number tells it
-- the store is newer than it supports.
CREATE TABLE kept_texts (
    hash   TEXT NOT NULL PRIMARY KEY,
    sealed BLOB NOT NULL
) STRICT;

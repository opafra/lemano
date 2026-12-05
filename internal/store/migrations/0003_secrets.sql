-- SPDX-FileCopyrightText: The Lemano Authors
-- SPDX-License-Identifier: Apache-2.0

-- Schema version 3: secrets the operator stores in Lemano.
--
-- A secret is a password or a private key that target files name as
-- secret://<name>. sealed is the value encrypted as blobs are, under a
-- fresh data key wrapped by the store's wrapping key, with the name as its
-- authenticated label: a sealed value copied to another row fails to open.
-- Nothing derived from the value is kept: no hash, no size. Secrets are
-- not part of any generation, record or hash chain.
CREATE TABLE secrets (
    name       TEXT    NOT NULL PRIMARY KEY,
    sealed     BLOB    NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

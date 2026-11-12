// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package connector defines how the engine reaches a target.
//
// A [Connector] opens a [Session] to a [Target]. A session runs scripts that
// arrive on standard input, optionally under sudo -n, streams their standard
// output back to the caller (the wire stream), captures standard error, and
// reports the privilege actually obtained and the host key it saw. The
// connector writes nothing on the host itself; what changes a host is the
// script a caller sends.
//
// Implementations live in subpackages: ssh is the real connector and fake
// replays recorded output for tests. Errors that callers act on (host key
// refused, authentication failed, unreachable, timeout, sudo not permitted)
// are defined here so every implementation reports them the same way.
package connector

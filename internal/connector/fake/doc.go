// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package fake is an in-memory connector that replays recorded output, for
// tests of the packages that use a connector.
//
// Each target is registered by name with the host key it presents and the
// responses its scripts produce, replayed in order. Timeouts behave as in
// a real connector: a response that takes longer than the target's
// command or pass timeout ends with a connector.TimeoutError after its
// output has been streamed, so callers can test partial passes.
package fake

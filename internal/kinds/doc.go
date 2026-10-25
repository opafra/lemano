// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package kinds loads and checks script kinds: the kinds whose read and
// apply steps are POSIX shell run on the target, declared by a kind.yaml,
// typed by a schema.json, and shipped in the binary from the repository's
// kinds/ directory.
//
// [Builtin] loads the built-in kinds once and fails if any declaration
// does not match the contract (schemas/kind.json, format 1), if a schema
// is not valid JSON Schema 2020-12, or if a read step is missing. A
// [Kind] then turns the fields a host reported into a typed status
// ([Kind.DecodeStatus]), checks it against its schema
// ([Kind.ValidateStatus]), and separates the volatile fields that are
// never stored ([Kind.SplitVolatile]).
//
// Kinds are read in a fixed order ([Order]), the order of use of the
// first Linux kinds, so that every pass reads them the same way.
package kinds

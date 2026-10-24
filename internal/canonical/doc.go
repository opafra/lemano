// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package canonical turns JSON into the one byte sequence that stands for
// it, and hashes that sequence, so that the same record gives the same hash
// on every machine and in every version of the engine.
//
// The canonical form is RFC 8785, the JSON Canonicalization Scheme: no
// insignificant whitespace, object members sorted by the UTF-16 code units
// of their names, strings escaped one way only, and numbers written the way
// ECMAScript writes them (4.50 becomes 4.5, 1E30 becomes 1e+30). [Transform]
// canonicalises JSON text, [Marshal] encodes a Go value with encoding/json
// and canonicalises the result, and [Sum] hashes canonical bytes into a
// [Digest], written sha256:<64 lowercase hex digits>.
//
// The scheme works on the I-JSON subset of JSON (RFC 7493), in which every
// number is an IEEE 754 double and every string is well-formed Unicode.
// This package enforces that subset instead of repairing the input, because
// a silent repair would let two different records share one hash:
//
//   - Text that is not valid UTF-8, and \u escapes that form an unpaired
//     surrogate, are rejected with [ErrInvalidUTF8]. [Marshal] rejects Go
//     strings that are not valid UTF-8 as well, where encoding/json would
//     replace the bad bytes with U+FFFD.
//   - An object that names a member twice, whether spelled the same way or
//     through escapes ("a" and "a"), is rejected with
//     [ErrDuplicateKey].
//   - An integer written without fraction or exponent must survive a trip
//     through a double: it is rejected with [ErrNumber] when its canonical
//     form would be a different number. Every integer of at most 15 digits
//     passes, and so does any longer one that is exactly the shortest form
//     of its double. [Marshal] is stricter and predictable: it rejects a Go
//     integer whose magnitude exceeds [MaxSafeInteger] (2^53-1). Records
//     carry larger values, such as byte counts and identifiers, as strings.
//   - A number whose value is not zero but rounds to zero as a double
//     (1e-400), or that is too large for a double (1e400), is rejected with
//     [ErrNumber]. Numbers written with a fraction or an exponent are
//     doubles by the writer's choice and are rounded as RFC 8785 says.
//
// Resource use is bounded: input larger than [MaxInputBytes] is rejected
// with [ErrTooLarge] and nesting deeper than [MaxDepth] with [ErrTooDeep].
// The canonicaliser builds a tree of the whole document, so memory use is a
// multiple of the input size (up to about ninety times for a document of tiny
// values); the limit is what keeps the total bounded.
//
// Errors name the kind of problem and never quote the input, since a record
// may hold sensitive values.
//
// The RFC 8785 implementation is github.com/gowebpki/jcs, used only in
// transform.go. Everything else here, including the checks above, is
// independent of it, so it can be replaced by an in-house implementation
// without touching callers.
//
// Hashes here are plain SHA-256. Keyed hashes of file content belong to
// the crypto package.
package canonical

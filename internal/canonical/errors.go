// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import "errors"

// Errors returned by [Transform] and [Marshal]. They are sentinels and
// carry no part of the input.
var (
	// ErrSyntax means the input is not well-formed JSON.
	ErrSyntax = errors.New("not well-formed JSON")
	// ErrInvalidUTF8 means a string is not well-formed Unicode: invalid
	// UTF-8 bytes, or a \u escape that is an unpaired surrogate.
	ErrInvalidUTF8 = errors.New("text is not well-formed Unicode")
	// ErrDuplicateKey means an object names the same member twice.
	ErrDuplicateKey = errors.New("duplicate object member name")
	// ErrNumber means a number cannot be carried exactly by an IEEE 754
	// double: an integer that would change value, a value too large for a
	// double, or a nonzero value that rounds to zero.
	ErrNumber = errors.New("number not representable as an IEEE 754 double")
	// ErrTooLarge means the input is longer than MaxInputBytes.
	ErrTooLarge = errors.New("input too large")
	// ErrTooDeep means arrays and objects nest deeper than MaxDepth.
	ErrTooDeep = errors.New("input nested too deeply")
)

// ErrInvalidDigest means a string is not of the form sha256:<64 lowercase
// hex digits>.
var ErrInvalidDigest = errors.New("invalid digest")

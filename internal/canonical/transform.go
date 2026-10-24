// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import (
	"strings"

	"github.com/gowebpki/jcs"
)

// Limits on what [Transform] and [Marshal] accept. They are constants, not
// options, so that every caller and every stored record obeys the same
// rules.
const (
	// MaxInputBytes is the longest JSON text accepted. The canonicaliser
	// holds the whole document as a tree, which for a document made of tiny
	// values ("[0,0,0,...]") costs about ninety times the input size in
	// memory, so at this limit the worst case is under a gigabyte. A
	// generation of a large server is a few megabytes at most, because it
	// holds one hash per resource, not the resources.
	MaxInputBytes = 8 << 20

	// MaxDepth is the deepest nesting of arrays and objects accepted. The
	// top-level array or object has depth 1. Records are a few levels deep;
	// the limit only has to stop hostile input.
	MaxDepth = 64
)

// Transform returns the RFC 8785 canonical form of the JSON text in data.
// It rejects what the scheme cannot carry exactly; see the package comment
// for the rules and the errors they give. Transform is idempotent: applied
// to its own output it returns that output unchanged. The result is a new
// slice; data is not modified.
func Transform(data []byte) ([]byte, error) {
	if len(data) > MaxInputBytes {
		return nil, ErrTooLarge
	}
	if len(data) == 0 {
		return nil, ErrSyntax
	}
	if err := precheck(data); err != nil {
		return nil, err
	}
	out, err := jcs.Transform(data)
	if err != nil {
		return nil, classify(err)
	}
	return out, nil
}

// classify maps the library's messages to this package's sentinels. The
// library's own text is dropped: it can quote up to 32 bytes of the input,
// and it names no position that would help a caller. A message the mapping
// does not know becomes ErrSyntax, which is always a correct answer for
// input the library refused.
func classify(err error) error {
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "Duplicate key"):
		return ErrDuplicateKey
	case strings.HasPrefix(msg, "Number out of range"),
		strings.HasPrefix(msg, "Invalid JSON number"):
		return ErrNumber
	case strings.HasPrefix(msg, "Maximum nesting depth"):
		return ErrTooDeep
	case strings.HasPrefix(msg, "Invalid UTF-8"),
		strings.HasPrefix(msg, "Invalid high surrogate"),
		strings.HasPrefix(msg, "Invalid low surrogate"),
		strings.HasPrefix(msg, "Missing surrogate"):
		return ErrInvalidUTF8
	default:
		return ErrSyntax
	}
}

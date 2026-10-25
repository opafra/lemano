// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"fmt"
	"strconv"
	"strings"
)

// Content size limits. A file larger than its target's limit keeps its
// metadata and a keyed hash of its content, without the content.
const (
	// DefaultContentLimit is 1 MiB, a common bound for configuration
	// objects.
	DefaultContentLimit int64 = 1 << 20
	// MaxContentLimit is the largest limit a target may set: 50 MB.
	MaxContentLimit int64 = 50_000_000
)

// Status fields the engine adds to, or removes from, a File object.
const (
	// SHA256Field is the plain SHA-256 a host reports for a regular file.
	// It is used to decide what to fetch and is never stored.
	SHA256Field = "sha256"
	// SizeField is the file's size in bytes.
	SizeField = "size"
	// TypeField is the file's type: file, symlink or dir.
	TypeField = "type"
	// SHA256MacField holds the keyed hash of the file's SHA-256, stored
	// for every regular file, so a later pass tells whether the content
	// changed without the content.
	SHA256MacField = "sha256Mac"
	// ContentHashField holds the keyed hash of a stored content.
	ContentHashField = "contentHash"
	// ContentField refers to the stored content: {"ref": "blob:<hash>"}.
	ContentField = "content"
	// OversizeField is true for a file larger than the content limit.
	OversizeField = "oversize"
)

// ParseContentLimit reads a target's contentLimit: a number of bytes,
// optionally followed by k (1000), M (1000000), Ki (1024) or Mi
// (1048576). It must be at least 1 byte and at most MaxContentLimit.
func ParseContentLimit(s string) (int64, error) {
	units := []struct {
		suffix string
		factor int64
	}{{"Ki", 1 << 10}, {"Mi", 1 << 20}, {"k", 1000}, {"M", 1_000_000}}
	factor := int64(1)
	num := s
	for _, u := range units {
		if n, ok := strings.CutSuffix(s, u.suffix); ok {
			num, factor = n, u.factor
			break
		}
	}
	n, err := strconv.ParseInt(num, 10, 64)
	if err != nil || n <= 0 || n > MaxContentLimit/factor {
		return 0, fmt.Errorf("content limit %q is not a size from 1 to %d bytes (for example 512Ki, 1Mi or 50M)", s, MaxContentLimit)
	}
	return n * factor, nil
}

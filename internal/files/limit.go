// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Content size limits. A file larger than its target's limit keeps its
// metadata and a keyed hash of its content, without the content.
const (
	// DefaultContentLimit is 1 MiB, a common bound for configuration
	// objects.
	DefaultContentLimit int64 = 1 << 20
	// MaxContentLimit is the largest limit a target may set: 50 MB.
	MaxContentLimit int64 = 50_000_000
	// DefaultAddedFileLimit is the largest file a target adds whose
	// content is stored: 256 KiB, more than any hand-written
	// configuration file, so that data read by mistake is not kept.
	DefaultAddedFileLimit int64 = 256 << 10
	// DefaultAddedFileCount is the number of files a target may add to a
	// pass: well below what a generation holds, so that a folder added
	// by mistake does not fill it.
	DefaultAddedFileCount = 1000
	// MaxAddedFileCount is the largest number a target may set.
	MaxAddedFileCount = 20000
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
	// ContentExcludedField is true for a file whose content the target
	// asks not to store (contentExcludePaths).
	ContentExcludedField = "contentExcluded"
	// BinaryField is true for stored content that is not text.
	BinaryField = "binary"
	// CredentialsField is true for a file that holds credentials by its
	// name or its content: neither its content nor a hash of it is kept.
	CredentialsField = "credentials"
	// AddedField is true for a file or folder the target adds to the
	// default places (includePaths, userFiles): a check and an export
	// take it whatever its place.
	AddedField = "added"
)

// EngineFields are the File status fields the engine sets. A host never
// reports them; any it sends are dropped before the engine fills them.
var EngineFields = []string{
	SHA256MacField, ContentHashField, ContentField, OversizeField,
	ContentExcludedField, BinaryField, ParkedCopiesField, CredentialsField, AddedField,
}

// Binary reports whether content is not text: it holds a NUL byte or is
// not valid UTF-8.
func Binary(content []byte) bool {
	return bytes.IndexByte(content, 0) >= 0 || !utf8.Valid(content)
}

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

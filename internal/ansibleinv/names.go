// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/opafra/lemano/internal/targets"
)

// maxNameLength is the longest target name, in bytes.
const maxNameLength = 253

// fallbackName is the name of a host none of whose characters can be in a
// target name.
const fallbackName = "host"

// nameMap is the target name chosen for one inventory name, and why it
// differs from it.
type nameMap struct {
	name   string
	reason string // empty when the name is the inventory name
}

// mapNames gives every inventory name a target name.
//
// A target name is lowercase letters, digits, '-' and '.', starting and
// ending with a letter or a digit. An inventory name is anything (Ansible
// keeps its case, and group-style names with '_' are everywhere), so a name
// that is not valid is made one: it is lowercased, each other character
// becomes '-', runs of '-' become one and the ends are trimmed. The mapping
// is deterministic, and a name that is already valid is never changed.
//
// When two inventory names give the same target name, the one that is
// already valid keeps it (it is never changed) and otherwise the first, in
// the sorted order of the inventory names, and each later one gets
// '-' and four hexadecimal digits of the SHA-256 of its own inventory name
// (more digits if even that is taken), so that the name depends on nothing
// but the inventory names and is the same at every import. No host is
// dropped for its name.
func mapNames(inventoryNames []string) map[string]nameMap {
	sorted := slices.Clone(inventoryNames)
	slices.Sort(sorted)

	out := make(map[string]nameMap, len(sorted))
	taken := make(map[string]bool, len(sorted))
	// A name that is already valid is never changed, so those claim their
	// names first; the others follow in sorted order.
	var rest []string
	for _, orig := range sorted {
		if targets.ValidName(orig) {
			out[orig] = nameMap{name: orig}
			taken[orig] = true
		} else {
			rest = append(rest, orig)
		}
	}
	for _, orig := range rest {
		base, empty := baseName(orig)
		name, reason := base, ""
		if base != orig {
			reason = "made a valid target name"
			if empty {
				reason = "no character of the name can be in a target name"
			}
		}
		if taken[name] {
			name = suffixed(base, orig, taken)
			reason = "another inventory name maps to the same target name: a hash of this one is added"
		}
		taken[name] = true
		out[orig] = nameMap{name: name, reason: reason}
	}
	return out
}

// baseName makes s a valid target name. empty is set when nothing of s
// could be kept and the name is [fallbackName].
func baseName(s string) (name string, empty bool) {
	if targets.ValidName(s) {
		return s, false
	}
	var sb strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			r += 'a' - 'A'
			fallthrough
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.':
			sb.WriteRune(r)
			lastDash = false
		default: // '-' and everything a target name refuses
			if !lastDash {
				sb.WriteByte('-')
			}
			lastDash = true
		}
	}
	name = trimName(sb.String())
	if len(name) > maxNameLength {
		name = trimName(name[:maxNameLength])
	}
	if name == "" {
		return fallbackName, true
	}
	return name, false
}

// trimName drops the leading and trailing characters that are not letters
// or digits.
func trimName(s string) string {
	return strings.Trim(s, "-.")
}

// suffixed returns base with a hash of orig, lengthened until the name is
// not taken.
func suffixed(base, orig string, taken map[string]bool) string {
	sum := sha256.Sum256([]byte(orig))
	digits := hex.EncodeToString(sum[:])
	for n := 4; n <= len(digits); n += 2 {
		room := maxNameLength - 1 - n
		b := base
		if len(b) > room {
			b = trimName(b[:room])
		}
		if name := b + "-" + digits[:n]; !taken[name] {
			return name
		}
	}
	// Every length of the hash is taken: a different inventory name would
	// have to be the SHA-256 of this one. Not reachable in practice.
	for i := 2; ; i++ {
		if name := base + "-" + digits + "-" + hex.EncodeToString([]byte{byte(i)}); !taken[name] {
			return name
		}
	}
}

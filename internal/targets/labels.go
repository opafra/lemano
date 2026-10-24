// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opafra/lemano/internal/discovery"
)

// The labels Lemano derives from what it discovers. A target file cannot
// set them.
const (
	LabelOS        = "os"
	LabelOSVersion = "os.version"
	LabelFamily    = "family"
	LabelArch      = "arch"
)

const (
	maxLabelLength = 63
	labelChars     = "-_."
)

// DerivedLabels returns the labels Lemano derives from the facts of the
// latest discovery: os (os-release ID), os.version (VERSION_ID), family
// and arch. A fact that was not read, or whose value could not be a label
// value, gives no label, so a selector never matches a guess.
func DerivedLabels(f discovery.Facts) map[string]string {
	labels := map[string]string{}
	set := func(name, value string) {
		if value != "" && validLabelValue(value) {
			labels[name] = value
		}
	}
	if f.OS != nil {
		set(LabelOS, f.OS.ID)
		set(LabelOSVersion, f.OS.VersionID)
	}
	set(LabelFamily, string(f.Family))
	set(LabelArch, f.Arch)
	return labels
}

// MergeLabels returns the labels a target is selected by: the ones its
// file declares, then the derived ones, which win. A file cannot declare a
// derived name, so the order only matters for hand-built input.
func MergeLabels(declared, derived map[string]string) map[string]string {
	merged := maps.Clone(declared)
	if merged == nil {
		merged = make(map[string]string, len(derived))
	}
	maps.Copy(merged, derived)
	return merged
}

// Selector is a parsed label selector: requirements that must all hold.
// The zero Selector selects everything.
type Selector struct {
	// reqs is sorted by key, one requirement per key.
	reqs []requirement
}

type requirement struct{ key, value string }

// ParseSelector parses a selector as discover -l takes it: key=value
// requirements separated by commas, all of which must match, for example
// "env=prod,role=web". "==" is accepted for "=". An empty string selects
// everything. A key that is repeated with two values is an error, as no
// target could match.
func ParseSelector(s string) (Selector, error) {
	if strings.TrimSpace(s) == "" {
		return Selector{}, nil
	}
	byKey := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return Selector{}, fmt.Errorf("invalid selector %q: empty requirement", s)
		}
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			return Selector{}, fmt.Errorf("invalid selector %q: %q is not key=value", s, part)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(strings.TrimPrefix(value, "="))
		if !validLabelName(key) {
			return Selector{}, fmt.Errorf("invalid selector %q: %q is not a label name", s, key)
		}
		if !validLabelValue(value) {
			return Selector{}, fmt.Errorf("invalid selector %q: %q is not a label value", s, value)
		}
		if prev, dup := byKey[key]; dup && prev != value {
			return Selector{}, fmt.Errorf("invalid selector %q: %q is required to be both %q and %q", s, key, prev, value)
		}
		byKey[key] = value
	}
	sel := Selector{reqs: make([]requirement, 0, len(byKey))}
	for _, key := range slices.Sorted(maps.Keys(byKey)) {
		sel.reqs = append(sel.reqs, requirement{key, byKey[key]})
	}
	return sel, nil
}

// Matches reports whether labels satisfy every requirement. A label that
// is absent never matches, not even key= against an absent key.
func (s Selector) Matches(labels map[string]string) bool {
	for _, r := range s.reqs {
		if v, ok := labels[r.key]; !ok || v != r.value {
			return false
		}
	}
	return true
}

// Empty reports whether the selector selects everything.
func (s Selector) Empty() bool { return len(s.reqs) == 0 }

// String returns the selector in canonical form, sorted by key.
func (s Selector) String() string {
	parts := make([]string, len(s.reqs))
	for i, r := range s.reqs {
		parts[i] = r.key + "=" + r.value
	}
	return strings.Join(parts, ",")
}

// validLabelName and validLabelValue repeat the patterns of
// schemas/target.json, so that a selector accepts what a file can declare
// and nothing else.
func validLabelName(s string) bool {
	return len(s) > 0 && len(s) <= maxLabelLength && alnumEnds(s) && onlyLabelChars(s)
}

func validLabelValue(s string) bool {
	return s == "" || (len(s) <= maxLabelLength && alnumEnds(s) && onlyLabelChars(s))
}

func alnumEnds(s string) bool {
	return isAlnumByte(s[0]) && isAlnumByte(s[len(s)-1])
}

func onlyLabelChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isAlnumByte(s[i]) && !strings.ContainsRune(labelChars, rune(s[i])) {
			return false
		}
	}
	return true
}

func isAlnumByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"fmt"
	"slices"
	"strings"
)

// checkReadFrom checks the field kind.yaml names in readFrom: the only
// identity field, or a string status field that is neither volatile (it
// would not be stored) nor sensitive (its stored value is a keyed hash,
// not a path). An empty name declares nothing.
func checkReadFrom(name string, identity []string, status fieldType, volatile, sensitive []string) error {
	if name == "" {
		return nil
	}
	if slices.Contains(identity, name) {
		if len(identity) != 1 {
			return fmt.Errorf("readFrom %s is one of several identity fields; it must be the only one, or a status field", name)
		}
		return nil
	}
	f, ok := status.props[name]
	switch {
	case !ok:
		return fmt.Errorf("readFrom %s is neither the identity nor a status field of schema.json", name)
	case f.kind != "string":
		return fmt.Errorf("readFrom %s must be a string in schema.json", name)
	case slices.Contains(volatile, name):
		return fmt.Errorf("readFrom %s is volatile, so it is not stored", name)
	case slices.Contains(sensitive, name):
		return fmt.Errorf("readFrom %s is sensitive, so its stored value is not a path", name)
	}
	return nil
}

// Source returns the path of the file an object of this kind was read
// from, given its identity and its stored status, and false when the
// kind does not say or the object does not hold an absolute path there.
func (k *Kind) Source(id string, status map[string]any) (string, bool) {
	var s string
	switch {
	case k.ReadFrom == "":
		return "", false
	case len(k.Identity) == 1 && k.Identity[0] == k.ReadFrom:
		s = id
	default:
		s, _ = status[k.ReadFrom].(string)
	}
	if !strings.HasPrefix(s, "/") {
		return "", false
	}
	return s, true
}

// Covers reports whether a gap reported for scope, the absolute path of
// a file or a directory, covers the file source: the same path, or a path
// below that directory.
func Covers(scope, source string) bool {
	if !strings.HasPrefix(scope, "/") {
		return false
	}
	if scope == source {
		return true
	}
	dir := strings.TrimSuffix(scope, "/") + "/"
	return strings.HasPrefix(source, dir)
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"fmt"
	"slices"
	"strings"
)

// Seal turns the value of a sensitive field into the text stored in its
// place: a keyed hash, deterministic for one store, so that an unchanged
// value keeps the record unchanged and a changed value changes it. It must
// never return the value itself.
type Seal func(value []byte) string

// anyElement in a sensitive path stands for every element of an array.
const anyElement = "*"

// checkSensitive checks one path of fields.sensitive against the kind's
// status schema: each part names a declared field, or is * on an array,
// and the path ends on a string. A sensitive field is never volatile
// (volatile fields are shown with each pass) nor part of the identity
// (the identity is shown wherever the object is named).
func checkSensitive(path string, status fieldType, volatile, identity []string) error {
	parts := strings.Split(path, ".")
	if slices.Contains(volatile, parts[0]) {
		return fmt.Errorf("sensitive field %s is also volatile; a volatile field is shown with each pass", path)
	}
	if slices.Contains(identity, parts[0]) {
		return fmt.Errorf("sensitive field %s is part of the identity, which is shown wherever the object is named", path)
	}
	if len(parts) > MaxFieldDepth {
		return fmt.Errorf("sensitive field %s nests more than %d levels", path, MaxFieldDepth)
	}
	cur := status
	for _, p := range parts {
		switch p {
		case anyElement:
			if cur.kind != "array" || cur.items == nil {
				return fmt.Errorf("sensitive field %s: * must follow an array of schema.json", path)
			}
			cur = *cur.items
		default:
			next, ok := cur.props[p]
			if cur.kind != "object" || !ok {
				return fmt.Errorf("sensitive field %s is not a status field of schema.json", path)
			}
			cur = next
		}
	}
	if cur.kind != "string" {
		return fmt.Errorf("sensitive field %s must be a string in schema.json, so that its keyed hash can stand in its place", path)
	}
	return nil
}

// SealSensitive replaces the value of every sensitive field of status,
// in place, by seal of it. A path that is absent from this status is
// skipped. Call it on a status that matched the kind's schema, so each
// sensitive value is a string.
func (k *Kind) SealSensitive(status map[string]any, seal Seal) {
	for _, path := range k.Sensitive {
		parts := strings.Split(path, ".")
		if v, ok := status[parts[0]]; ok {
			status[parts[0]] = sealAt(v, parts[1:], seal)
		}
	}
}

// sealAt returns v with the field that parts lead to sealed.
func sealAt(v any, parts []string, seal Seal) any {
	if len(parts) == 0 {
		if s, ok := v.(string); ok {
			return seal([]byte(s))
		}
		return v
	}
	switch x := v.(type) {
	case map[string]any:
		if c, ok := x[parts[0]]; ok {
			x[parts[0]] = sealAt(c, parts[1:], seal)
		}
	case []any:
		if parts[0] == anyElement {
			for i, c := range x {
				x[i] = sealAt(c, parts[1:], seal)
			}
		}
	}
	return v
}

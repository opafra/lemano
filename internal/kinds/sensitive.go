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
	// A check of the value itself would not hold for the keyed hash that
	// replaces it, and its failure would describe the value.
	if len(cur.constraints) > 0 {
		return fmt.Errorf("sensitive field %s must not check its value in schema.json (%s)", path, strings.Join(cur.constraints, ", "))
	}
	return nil
}

// keyedIDLength is how many hexadecimal digits of the keyed hash a keyed
// identity keeps: short enough to read, and without the store's key it
// cannot be checked against a guess.
const keyedIDLength = 12

// KeyIdentity returns id with its last part, the SHA-256 the step sent
// for the keyed identity field (64 lowercase hexadecimal digits, maybe
// followed by #2, #3...), replaced by the first 12 hexadecimal digits of
// its keyed hash. An id whose last part is not such a digest comes back
// as it is; ok is false for one that starts like a digest but does not
// end like one. For a kind without a keyed identity, id comes back as it
// is.
func (k *Kind) KeyIdentity(id string, seal Seal) (string, bool) {
	if k.KeyedIdentity == "" {
		return id, true
	}
	head, last := "", id
	if i := strings.LastIndexByte(id, '/'); i >= 0 {
		head, last = id[:i+1], id[i+1:]
	}
	// An identity whose last part is not a SHA-256 (a Cron periodic
	// script, named by its path) is kept as it is. One that starts like a
	// SHA-256 but goes on otherwise is refused rather than kept, so a
	// plain hash is never stored by mistake.
	if len(last) < 64 || strings.Trim(last[:64], "0123456789abcdefABCDEF") != "" {
		return id, true
	}
	digest, dup, hasDup := strings.Cut(last, "#")
	if len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" ||
		(hasDup && (dup == "" || strings.Trim(dup, "0123456789") != "")) {
		return "", false
	}
	if hasDup {
		dup = "#" + dup
	}
	keyed, ok := strings.CutPrefix(seal([]byte(digest)), "hmac-sha256:")
	if !ok || len(keyed) < keyedIDLength {
		return "", false
	}
	return head + keyed[:keyedIDLength] + dup, true
}

// Keep stores the text of a kept sensitive field, encrypted, under the
// keyed hash that stands in its place in the record.
type Keep func(sealed string, text []byte) error

// SealSensitive replaces the value of every sensitive field of status,
// in place, by seal of it. A path that is absent from this status is
// skipped. Call it on a status that matched the kind's schema, so each
// sensitive value is a string. The text of a field the kind keeps is also
// given to keep, which may be nil; the first error it returns is returned
// once every field is sealed.
func (k *Kind) SealSensitive(status map[string]any, seal Seal, keep Keep) error {
	var first error
	for _, path := range k.Sensitive {
		parts := strings.Split(path, ".")
		s := seal
		if keep != nil && slices.Contains(k.Kept, path) {
			s = func(value []byte) string {
				sealed := seal(value)
				if err := keep(sealed, value); err != nil && first == nil {
					first = err
				}
				return sealed
			}
		}
		if v, ok := status[parts[0]]; ok {
			status[parts[0]] = sealAt(v, parts[1:], s)
		}
	}
	return first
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

// IsSensitive reports whether the status field at path is one of the
// kind's sensitive fields. path holds the field names from the status
// down, with array elements as their index ("rules", "0", "commands",
// "1"), as a field-by-field comparison walks a record.
func (k *Kind) IsSensitive(path []string) bool {
	for _, pattern := range k.Sensitive {
		parts := strings.Split(pattern, ".")
		if len(parts) != len(path) {
			continue
		}
		match := true
		for i, p := range parts {
			if p == anyElement {
				if !isIndex(path[i]) {
					match = false
					break
				}
				continue
			}
			if p != path[i] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// isIndex reports whether s is an array index: decimal digits.
func isIndex(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

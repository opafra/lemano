// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
)

// objectFields lists the fields that differ between two stored records of
// one object, the one with hash a and the one with hash b.
func (e *Engine) objectFields(ctx context.Context, key string, a, b canonical.Digest) ([]v1alpha1.FieldChange, error) {
	ra, err := e.readRecord(ctx, key, a)
	if err != nil {
		return nil, err
	}
	rb, err := e.readRecord(ctx, key, b)
	if err != nil {
		return nil, err
	}
	kind, _, _ := strings.Cut(key, "/")
	k, _ := e.kinds.Get(kind)
	return diffRecords(k, ra, rb), nil
}

// readRecord reads a stored object record as a JSON tree, numbers kept as
// written.
func (e *Engine) readRecord(ctx context.Context, key string, h canonical.Digest) (map[string]any, error) {
	doc, err := e.store.Object(ctx, h)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var rec map[string]any
	if err := dec.Decode(&rec); err != nil {
		return nil, fmt.Errorf("object %s: %w: %w", key, store.ErrCorrupt, err)
	}
	return rec, nil
}

// fieldsOf fills d.Fields with the fields of each changed object.
func (e *Engine) fieldsOf(ctx context.Context, d *v1alpha1.ObjectDiff, a, b map[string]canonical.Digest) error {
	for _, key := range d.Changed {
		f, err := e.objectFields(ctx, key, a[key], b[key])
		if err != nil {
			return err
		}
		if d.Fields == nil {
			d.Fields = map[string][]v1alpha1.FieldChange{}
		}
		d.Fields[key] = f
	}
	return nil
}

// diffRecords compares two records of one object field by field: every
// member but kind and id, which name the object and are the same in both.
// Nested objects are compared member by member and arrays element by
// element, down to the values that differ; a field added or removed with
// members of its own is listed member by member, so that each sensitive
// value is a change of its own and never travels inside another value.
//
// k is the object's kind, or nil when the engine no longer knows it; a
// sensitive field is then recognised by its stored form, a keyed hash.
func diffRecords(k *kinds.Kind, a, b map[string]any) []v1alpha1.FieldChange {
	a, b = maps.Clone(a), maps.Clone(b)
	for _, m := range []map[string]any{a, b} {
		delete(m, "kind")
		delete(m, "id")
	}
	d := fieldDiff{kind: k}
	d.compare(nil, a, b, true, true)
	slices.SortStableFunc(d.out, func(x, y v1alpha1.FieldChange) int { return comparePaths(x.Path, y.Path) })
	return d.out
}

// fieldDiff collects the changes of one comparison.
type fieldDiff struct {
	kind *kinds.Kind
	out  []v1alpha1.FieldChange
}

// compare compares the values at path; hasA and hasB say whether each
// side has one.
func (d *fieldDiff) compare(path []string, a, b any, hasA, hasB bool) {
	switch {
	case !hasA && !hasB:
		return
	case !hasA:
		d.leaves(path, b, v1alpha1.FieldAdd)
		return
	case !hasB:
		d.leaves(path, a, v1alpha1.FieldRemove)
		return
	}
	ma, aMap := a.(map[string]any)
	mb, bMap := b.(map[string]any)
	if aMap && bMap {
		union := maps.Clone(ma)
		maps.Copy(union, mb)
		for _, k := range slices.Sorted(maps.Keys(union)) {
			va, okA := ma[k]
			vb, okB := mb[k]
			d.compare(append(slices.Clip(path), k), va, vb, okA, okB)
		}
		return
	}
	la, aList := a.([]any)
	lb, bList := b.([]any)
	if aList && bList {
		for i := range max(len(la), len(lb)) {
			var va, vb any
			if i < len(la) {
				va = la[i]
			}
			if i < len(lb) {
				vb = lb[i]
			}
			d.compare(append(slices.Clip(path), strconv.Itoa(i)), va, vb, i < len(la), i < len(lb))
		}
		return
	}
	if composite(a) || composite(b) {
		// An object became a list, or a value became an object: the old
		// members go and the new ones come, each on its own.
		d.leaves(path, a, v1alpha1.FieldRemove)
		d.leaves(path, b, v1alpha1.FieldAdd)
		return
	}
	if sameScalar(a, b) {
		return
	}
	d.add(path, v1alpha1.FieldReplace, a, b)
}

// leaves records an added or removed value: each member of a non-empty
// object or array on its own, any other value as it is.
func (d *fieldDiff) leaves(path []string, v any, op string) {
	switch x := v.(type) {
	case map[string]any:
		if len(x) > 0 {
			for _, k := range slices.Sorted(maps.Keys(x)) {
				d.leaves(append(slices.Clip(path), k), x[k], op)
			}
			return
		}
	case []any:
		if len(x) > 0 {
			for i, e := range x {
				d.leaves(append(slices.Clip(path), strconv.Itoa(i)), e, op)
			}
			return
		}
	}
	if op == v1alpha1.FieldAdd {
		d.add(path, op, nil, v)
	} else {
		d.add(path, op, v, nil)
	}
}

// add records one change. A sensitive field keeps neither value.
func (d *fieldDiff) add(path []string, op string, from, to any) {
	c := v1alpha1.FieldChange{Path: pointer(path), Op: op}
	if d.sensitive(path, from, to) {
		c.Sensitive = true
		d.out = append(d.out, c)
		return
	}
	if op != v1alpha1.FieldAdd {
		c.From = rawJSON(from)
	}
	if op != v1alpha1.FieldRemove {
		c.To = rawJSON(to)
	}
	d.out = append(d.out, c)
}

// sensitive reports whether the field at path holds a sensitive value: a
// status field the kind declares sensitive, or, for a kind the engine no
// longer knows, a status value stored as a keyed hash.
func (d *fieldDiff) sensitive(path []string, from, to any) bool {
	if len(path) < 2 || path[0] != "status" {
		return false
	}
	if d.kind != nil {
		return d.kind.IsSensitive(path[1:])
	}
	return valueHoldsKeyedHash(from) || valueHoldsKeyedHash(to)
}

func composite(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// sameScalar compares two values that are neither objects nor arrays.
// Numbers are compared as written, as the canonical form writes them.
func sameScalar(a, b any) bool {
	return a == b
}

// rawJSON encodes a value read from a record back to JSON.
func rawJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		// A value just decoded from JSON always encodes again.
		return json.RawMessage("null")
	}
	return b
}

// pointer writes a path as a JSON Pointer (RFC 6901): each part after a
// slash, with "~" written "~0" and "/" written "~1".
func pointer(path []string) string {
	var sb strings.Builder
	for _, p := range path {
		sb.WriteByte('/')
		sb.WriteString(strings.NewReplacer("~", "~0", "/", "~1").Replace(p))
	}
	return sb.String()
}

// comparePaths orders JSON Pointers part by part, array indexes by number,
// so that /status/a/10 comes after /status/a/9.
func comparePaths(x, y string) int {
	px, py := strings.Split(x, "/"), strings.Split(y, "/")
	for i := range min(len(px), len(py)) {
		if px[i] == py[i] {
			continue
		}
		nx, errX := strconv.Atoi(px[i])
		ny, errY := strconv.Atoi(py[i])
		if errX == nil && errY == nil {
			return nx - ny
		}
		return strings.Compare(px[i], py[i])
	}
	return len(px) - len(py)
}

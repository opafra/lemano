// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ErrNotUTF8 is wrapped by DecodeStatus when a string field is not valid
// UTF-8. Such a value says something about one object (a file name or a
// link target in another encoding), not about the step that read it.
var ErrNotUTF8 = errors.New("is not valid UTF-8")

// MaxFieldDepth bounds how deeply field names nest ("a.0.b" is depth 3).
const MaxFieldDepth = 8

// MaxArrayItems bounds the index of an array field.
const MaxArrayItems = 100000

// fieldType is the type of a field as its schema declares it: enough to
// turn the text a host sent into a JSON value.
type fieldType struct {
	// kind is "object", "array", "string", "integer", "number",
	// "boolean", or "" when the schema does not say.
	kind  string
	props map[string]fieldType
	items *fieldType
	// constraints lists the keywords of the node that check a string's
	// value (enum, const, pattern, format, maxLength): a sensitive field
	// may have none, since its keyed hash takes its place.
	constraints []string
}

// typeOf reads the type of a schema node. Only inline types are read: a
// kind's status fields are declared in its own schema without $ref.
func typeOf(s map[string]any) fieldType {
	t := fieldType{}
	switch v := s["type"].(type) {
	case string:
		t.kind = v
	case []any:
		for _, x := range v {
			if name, ok := x.(string); ok && name != "null" {
				t.kind = name
				break
			}
		}
	}
	for _, kw := range []string{"enum", "const", "pattern", "format", "maxLength"} {
		if _, ok := s[kw]; ok {
			t.constraints = append(t.constraints, kw)
		}
	}
	if props, ok := s["properties"].(map[string]any); ok {
		if t.kind == "" {
			t.kind = "object"
		}
		t.props = map[string]fieldType{}
		for name, p := range props {
			if pm, ok := p.(map[string]any); ok {
				t.props[name] = typeOf(pm)
			}
		}
	}
	if items, ok := s["items"].(map[string]any); ok {
		if t.kind == "" {
			t.kind = "array"
		}
		it := typeOf(items)
		t.items = &it
	}
	return t
}

// Field is one field of one object as a host reported it: a dotted name
// ("sources.0.file") and its raw value.
type Field struct {
	Name  string
	Value []byte
}

// DecodeStatus builds an object's status from the fields a host
// reported. A dot in a name nests objects and a number indexes an array;
// each value is typed by the kind's schema: a string (valid UTF-8), an
// integer, a number, or a boolean ("true" or "false"). A field the schema
// does not declare is kept as a string, for ValidateStatus to refuse.
// Errors name fields, never values.
func (k *Kind) DecodeStatus(fields []Field) (map[string]any, error) {
	root := &node{}
	for _, f := range fields {
		if err := root.insert(f.Name, strings.Split(f.Name, "."), f.Value); err != nil {
			return nil, err
		}
	}
	v, err := root.build(k.status, "")
	if err != nil {
		return nil, err
	}
	out, _ := v.(map[string]any)
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// node is one level of the field tree being built.
type node struct {
	value    []byte
	leaf     bool
	children map[string]*node
}

func (n *node) insert(full string, parts []string, value []byte) error {
	if len(parts) > MaxFieldDepth {
		return fmt.Errorf("field %s nests more than %d levels", full, MaxFieldDepth)
	}
	for _, p := range parts {
		if p == "" {
			return fmt.Errorf("field %q has an empty part", full)
		}
	}
	cur := n
	for i, p := range parts {
		if cur.leaf {
			return fmt.Errorf("field %s is both a value and has fields", full)
		}
		if cur.children == nil {
			cur.children = map[string]*node{}
		}
		child, ok := cur.children[p]
		if !ok {
			child = &node{}
			cur.children[p] = child
		}
		if i == len(parts)-1 {
			if child.leaf || child.children != nil {
				return fmt.Errorf("field %s is reported more than once", full)
			}
			child.leaf = true
			child.value = value
		}
		cur = child
	}
	return nil
}

func (n *node) build(t fieldType, at string) (any, error) {
	if n.leaf {
		return scalar(t, at, n.value)
	}
	isIndex := len(n.children) > 0
	for name := range n.children {
		if !isNumber(name) {
			isIndex = false
		}
	}
	if t.kind == "array" || (t.kind == "" && isIndex) {
		if !isIndex {
			return nil, fmt.Errorf("field %s is an array: its parts must be indexes", at)
		}
		items := make([]any, len(n.children))
		for name, child := range n.children {
			i, err := strconv.Atoi(name)
			if err != nil || i >= len(n.children) || i >= MaxArrayItems || (len(name) > 1 && name[0] == '0') {
				return nil, fmt.Errorf("field %s: the indexes must run from 0 without gaps", at)
			}
			it := fieldType{}
			if t.items != nil {
				it = *t.items
			}
			v, err := child.build(it, join(at, name))
			if err != nil {
				return nil, err
			}
			items[i] = v
		}
		return items, nil
	}
	if t.kind != "" && t.kind != "object" {
		return nil, fmt.Errorf("field %s is of type %s, not an object", at, t.kind)
	}
	out := make(map[string]any, len(n.children))
	for _, name := range slices.Sorted(maps.Keys(n.children)) {
		v, err := n.children[name].build(t.props[name], join(at, name))
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
	return out, nil
}

func join(at, name string) string {
	if at == "" {
		return name
	}
	return at + "." + name
}

func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func scalar(t fieldType, at string, value []byte) (any, error) {
	s := string(value)
	switch t.kind {
	case "integer":
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("field %s is not an integer", at)
		}
		return n, nil
	case "number":
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return nil, fmt.Errorf("field %s is not a number", at)
		}
		return f, nil
	case "boolean":
		switch s {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		return nil, fmt.Errorf("field %s is not true or false", at)
	case "object", "array":
		return nil, fmt.Errorf("field %s is of type %s and needs nested fields", at, t.kind)
	}
	if !utf8.ValidString(s) {
		return nil, fmt.Errorf("field %s: %w", at, ErrNotUTF8)
	}
	return s, nil
}

// ValidateStatus checks a status against the kind's schema.json. The
// error names the failing locations and keywords, never the values.
func (k *Kind) ValidateStatus(status map[string]any) error {
	err := k.schema.Validate(map[string]any{"status": jsonValue(status)})
	if err == nil {
		return nil
	}
	// Only where and which keyword: a validator's own message can quote
	// the value, which may be sensitive.
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return errors.New("status does not match schema.json")
	}
	return errors.New("status does not match schema.json at " + describe(err))
}

// jsonValue converts decoded numbers to json.Number, the form the
// validator reads numbers in.
func jsonValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, c := range x {
			out[k] = jsonValue(c)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, c := range x {
			out[i] = jsonValue(c)
		}
		return out
	case int64:
		return json.Number(strconv.FormatInt(x, 10))
	case float64:
		return json.Number(strconv.FormatFloat(x, 'g', -1, 64))
	default:
		return v
	}
}

// SplitVolatile returns the status without its volatile fields, the part
// stored in object records, and the volatile fields on their own (nil
// when there are none).
func (k *Kind) SplitVolatile(status map[string]any) (stored, volatile map[string]any) {
	stored = make(map[string]any, len(status))
	for name, v := range status {
		if slices.Contains(k.Volatile, name) {
			if volatile == nil {
				volatile = map[string]any{}
			}
			volatile[name] = v
			continue
		}
		stored[name] = v
	}
	return stored, volatile
}

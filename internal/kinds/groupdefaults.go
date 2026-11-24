// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"fmt"
	"reflect"
	"slices"
)

// GroupDefault is a value that a declaration of a group of the kind writes
// once, when a resource has it.
type GroupDefault struct {
	Field string
	Value any
}

// GroupDefaults returns the kind's fixed group defaults, in the order of
// its schema.json.
func (k *Kind) GroupDefaults() []GroupDefault {
	return slices.Clone(k.groupDefaults)
}

// checkGroupDefaults checks the groupDefaults of kind.yaml against the
// kind's schema.json and returns them in the order of its fields. A
// default is a declared field with a valid value that is not the field's
// own default; a resource's content is never one.
func checkGroupDefaults(k *Kind, declared map[string]any) ([]GroupDefault, error) {
	var out []GroupDefault
	for _, f := range k.spec {
		v, ok := declared[f.Name]
		if !ok {
			continue
		}
		if f.Name == "content" || f.Name == "source" {
			return nil, fmt.Errorf("groupDefaults: %s holds a resource's own content and is never a default", f.Name)
		}
		if f.HasDefault && reflect.DeepEqual(f.Default, v) {
			return nil, fmt.Errorf("groupDefaults: %s is the field's own default, which a declaration never writes", f.Name)
		}
		if err := k.ValidateSpec(map[string]any{f.Name: v}); err != nil {
			return nil, fmt.Errorf("groupDefaults: %s: %w", f.Name, err)
		}
		out = append(out, GroupDefault{Field: f.Name, Value: v})
	}
	for name := range declared {
		if _, ok := k.SpecField(name); !ok {
			return nil, fmt.Errorf("groupDefaults: %s is not a field of schema.json", name)
		}
	}
	return out, nil
}

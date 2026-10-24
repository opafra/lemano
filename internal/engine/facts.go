// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
)

// generationFacts reads the facts a generation records. A generation
// without an observation records none.
func generationFacts(g store.Generation) (discovery.Facts, error) {
	var f discovery.Facts
	if g.Observation == nil || len(g.Observation.Facts) == 0 {
		return f, nil
	}
	if err := json.Unmarshal(g.Observation.Facts, &f); err != nil {
		return f, fmt.Errorf("generation %d of %s: facts: %w: %w", g.Seq, g.Target, store.ErrCorrupt, err)
	}
	return f, nil
}

// recordedFacts returns the facts a generation records for f: the
// counted ones, in canonical JSON. The volatile facts go to the pass.
func recordedFacts(f discovery.Facts) (json.RawMessage, error) {
	b, err := canonical.Marshal(f.Counted())
	if err != nil {
		return nil, fmt.Errorf("encode facts: %w", err)
	}
	return b, nil
}

// flattenFacts returns each fact under its dotted name ("os.versionId"),
// as canonical JSON. Objects are walked; other values, arrays included,
// are leaves.
func flattenFacts(f discovery.Facts) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(f.Counted())
	if err != nil {
		return nil, fmt.Errorf("encode facts: %w", err)
	}
	var tree map[string]any
	if err := json.Unmarshal(b, &tree); err != nil {
		return nil, fmt.Errorf("decode facts: %w", err)
	}
	out := map[string]json.RawMessage{}
	var walk func(prefix string, v any) error
	walk = func(prefix string, v any) error {
		if m, ok := v.(map[string]any); ok {
			for k, child := range m {
				name := k
				if prefix != "" {
					name = prefix + "." + k
				}
				if err := walk(name, child); err != nil {
					return err
				}
			}
			return nil
		}
		c, err := canonical.Marshal(v)
		if err != nil {
			return err
		}
		out[prefix] = c
		return nil
	}
	if err := walk("", tree); err != nil {
		return nil, fmt.Errorf("flatten facts: %w", err)
	}
	return out, nil
}

// diffFacts lists the counted facts that differ between old and new, by
// dotted name, sorted.
func diffFacts(old, cur discovery.Facts) ([]v1alpha1.FactChange, error) {
	a, err := flattenFacts(old)
	if err != nil {
		return nil, err
	}
	b, err := flattenFacts(cur)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for k := range a {
		names[k] = true
	}
	for k := range b {
		names[k] = true
	}
	changes := []v1alpha1.FactChange{}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		va, vb := a[name], b[name]
		if bytes.Equal(va, vb) {
			continue
		}
		changes = append(changes, v1alpha1.FactChange{Name: name, Old: va, New: vb})
	}
	return changes, nil
}

// changedNames returns the names of the facts in changes.
func changedNames(changes []v1alpha1.FactChange) []string {
	out := make([]string, len(changes))
	for i, c := range changes {
		out[i] = c.Name
	}
	return out
}

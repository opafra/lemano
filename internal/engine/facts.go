// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/crypto"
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

// keepMemorySize gives cur the memory size prev records when the two
// differ by less than 1%: the kernel reports a slightly different total
// from one boot to the next, as what it reserves at boot varies, and that
// is not a change of the host. The size kept is the earlier one, so small
// differences never add up to a change.
func keepMemorySize(prev discovery.Facts, cur *discovery.Facts) {
	if prev.MemoryBytes == nil || cur.MemoryBytes == nil {
		return
	}
	p, c := *prev.MemoryBytes, *cur.MemoryBytes
	d := c - p
	if d < 0 {
		d = -d
	}
	if d < p/100 {
		kept := p
		cur.MemoryBytes = &kept
	}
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
		c := v1alpha1.FactChange{Name: name, Old: va, New: vb}
		if sensitiveFact(name, va, vb) {
			// Neither value is shown, not even the keyed hash that
			// stands in the record for the secret one; the operation
			// says whether the fact appeared, went or changed.
			c = v1alpha1.FactChange{Name: name, Sensitive: true, Op: v1alpha1.FieldReplace}
			switch {
			case len(va) == 0:
				c.Op = v1alpha1.FieldAdd
			case len(vb) == 0:
				c.Op = v1alpha1.FieldRemove
			}
		}
		changes = append(changes, c)
	}
	return changes, nil
}

// sensitiveFact reports whether the fact called name holds a value that a
// diff must not show: a setting of ssh.effective that Lemano keeps sealed
// (its keyword says so), or any fact whose stored value holds a keyed hash,
// which stands in for something that was not stored.
func sensitiveFact(name string, values ...json.RawMessage) bool {
	if keyword, ok := strings.CutPrefix(name, "ssh.effective."); ok && slices.Contains(discovery.SensitiveSSHSettings(), keyword) {
		return true
	}
	for _, raw := range values {
		if holdsKeyedHash(raw) {
			return true
		}
	}
	return false
}

// holdsKeyedHash reports whether a JSON value is, or holds in an array or
// an object, a string with a keyed hash in it: as a whole, or as one of
// its words ("sftp hmac-sha256:..." keeps a subsystem's name before the
// hash of its command).
func holdsKeyedHash(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var v any
	return json.Unmarshal(raw, &v) == nil && valueHoldsKeyedHash(v)
}

// valueHoldsKeyedHash is holdsKeyedHash for a value already decoded from
// JSON.
func valueHoldsKeyedHash(v any) bool {
	switch x := v.(type) {
	case string:
		for _, word := range strings.Fields(x) {
			if _, err := crypto.ParseKeyedHash(word); err == nil {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(x, valueHoldsKeyedHash)
	case map[string]any:
		for _, e := range x {
			if valueHoldsKeyedHash(e) {
				return true
			}
		}
	}
	return false
}

// changedNames returns the names of the facts in changes.
func changedNames(changes []v1alpha1.FactChange) []string {
	out := make([]string, len(changes))
	for i, c := range changes {
		out[i] = c.Name
	}
	return out
}

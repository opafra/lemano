// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"slices"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/kinds"
)

// neverDefault are the fields that carry a resource's own content: two
// files that happen to hold the same text do not share a default.
var neverDefault = map[string]bool{"content": true, "source": true}

// minShared is the fewest resources that must share a value for it to be
// written once as a group's default.
const minShared = 2

// groupResources groups the resources of one kind, in the order given.
//
// A value is a default of a field when more than half of the group's
// resources that are not absent set the field to it, and at least
// minShared of them do (a strict majority is unique). An item
// that lacks a defaulted field writes it as null, which removes the
// inherited value; one with another value writes its value. A resource
// declared absent never takes defaults and does not count towards them:
// it is an item with its own spec. A resource that has comments is always
// an item, so its comments stay above it. Expanding the defaults (see
// DeclaredGroup.Expand) gives back each resource's own declaration, field
// for field.
func groupResources(k *kinds.Kind, resources []v1alpha1.DeclaredResource) v1alpha1.DeclaredGroup {
	g := v1alpha1.DeclaredGroup{Kind: k.Name}
	if len(resources) == 0 {
		return g
	}
	var present []v1alpha1.DeclaredResource
	for _, r := range resources {
		if !v1alpha1.Absent(r.Spec) {
			present = append(present, r)
		}
	}
	defaults := map[string]string{}
	for _, f := range k.SpecFields() {
		if neverDefault[f.Name] {
			continue
		}
		if v, key, ok := majorityValue(present, f.Name); ok {
			if g.Defaults == nil {
				g.Defaults = map[string]any{}
			}
			g.Defaults[f.Name] = v
			g.DefaultsOrder = append(g.DefaultsOrder, f.Name)
			defaults[f.Name] = key
		}
	}
	for _, r := range resources {
		item := v1alpha1.DeclaredItem{Name: r.Name, Comments: r.Comments}
		absent := v1alpha1.Absent(r.Spec)
		for _, f := range k.SpecFields() {
			v, set := r.Spec[f.Name]
			key, isDefault := defaults[f.Name]
			switch {
			case absent || !isDefault:
				if !set {
					continue
				}
			case !set:
				v = nil
			case jsonKey(v) == key:
				continue
			}
			if item.Spec == nil {
				item.Spec = map[string]any{}
			}
			item.Spec[f.Name] = v
			item.Order = append(item.Order, f.Name)
		}
		if item.Spec == nil && len(item.Comments) == 0 && !absent {
			g.Names = append(g.Names, r.Name)
			continue
		}
		g.Items = append(g.Items, item)
	}
	slices.Sort(g.Names)
	return g
}

// majorityValue returns the value of the field that more than half of the
// resources set, with its JSON form, when at least minShared of them do.
func majorityValue(resources []v1alpha1.DeclaredResource, field string) (any, string, bool) {
	counts := map[string]int{}
	first := map[string]any{}
	for _, r := range resources {
		v, set := r.Spec[field]
		if !set {
			continue
		}
		form := jsonKey(v)
		counts[form]++
		if _, seen := first[form]; !seen {
			first[form] = v
		}
	}
	for form, c := range counts {
		if c >= minShared && 2*c > len(resources) {
			return first[form], form, true
		}
	}
	return nil, "", false
}

// jsonKey is the form two values are compared in: numbers decoded from
// JSON and counted by the engine compare equal.
func jsonKey(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "?"
	}
	return string(b)
}

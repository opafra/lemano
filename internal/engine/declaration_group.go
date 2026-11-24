// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"slices"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/kinds"
)

// groupResources groups the resources of one kind, in the order given.
//
// The group's defaults are the kind's fixed group defaults (kind.yaml) that
// at least one of its resources that are not absent has: they come from
// the kind, never from the resources, so one resource cannot move them. An
// item that lacks a defaulted field writes it as null, which removes the
// inherited value; one with another value writes its value. A resource
// declared absent never takes defaults and does not count towards them: it
// is an item with its own spec. A resource that has comments is always an
// item, so its comments stay above it. Expanding the defaults (see
// DeclaredGroup.Expand) gives back each resource's own declaration, field
// for field.
func groupResources(k *kinds.Kind, resources []v1alpha1.DeclaredResource) v1alpha1.DeclaredGroup {
	g := v1alpha1.DeclaredGroup{Kind: k.Name}
	if len(resources) == 0 {
		return g
	}
	defaults := map[string]string{}
	for _, d := range k.GroupDefaults() {
		key := jsonKey(d.Value)
		if !slices.ContainsFunc(resources, func(r v1alpha1.DeclaredResource) bool {
			v, set := r.Spec[d.Field]
			return set && !v1alpha1.Absent(r.Spec) && jsonKey(v) == key
		}) {
			continue
		}
		if g.Defaults == nil {
			g.Defaults = map[string]any{}
		}
		g.Defaults[d.Field] = d.Value
		g.DefaultsOrder = append(g.DefaultsOrder, d.Field)
		defaults[d.Field] = key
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

// jsonKey is the form two values are compared in: numbers decoded from
// JSON and counted by the engine compare equal.
func jsonKey(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "?"
	}
	return string(b)
}

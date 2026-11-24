// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

// The defaults are the kind's own list, never a value that most resources
// of the group share: a value the kind does not fix is written on each
// resource that has it. A resource that lacks a default writes null, which
// removes it, and expansion gives back what it declared.
func TestGroupResourcesFixedDefaultsAndNull(t *testing.T) {
	k := builtinKind(t, "Service")
	in := []v1alpha1.DeclaredResource{
		svc("a", map[string]any{"state": "running", "enabled": true}),
		svc("b", map[string]any{"state": "running", "enabled": true}),
		svc("c", map[string]any{"enabled": true}),
	}
	g := groupResources(k, in)
	if diff := cmp.Diff(map[string]any{"state": "running"}, g.Defaults); diff != "" {
		t.Errorf("defaults, where enabled is not fixed by the kind (-want +got):\n%s", diff)
	}
	if len(g.Items) != 3 {
		t.Fatalf("items = %+v", g.Items)
	}
	if v, ok := g.Items[2].Spec["state"]; !ok || v != nil {
		t.Errorf("item c = %v, want state null", g.Items[2].Spec)
	}
	for _, r := range g.Expand() {
		for _, want := range in {
			if r.Name == want.Name {
				if diff := cmp.Diff(want.Spec, r.Spec); diff != "" {
					t.Errorf("%s expands to (-want +got):\n%s", r.Name, diff)
				}
			}
		}
	}

	// A group of one resource has the default too: it does not depend on
	// how many resources there are.
	one := groupResources(k, []v1alpha1.DeclaredResource{svc("a", map[string]any{"state": "running"})})
	if diff := cmp.Diff(map[string]any{"state": "running"}, one.Defaults); diff != "" || !slices.Equal(one.Names, []string{"a"}) {
		t.Errorf("a group of one: defaults %v, names %v", one.Defaults, one.Names)
	}
	// A default no resource has is not written.
	none := groupResources(k, []v1alpha1.DeclaredResource{svc("a", map[string]any{"state": "stopped"}), svc("b", map[string]any{"enabled": true})})
	if none.Defaults != nil {
		t.Errorf("a default nobody has is written: %v", none.Defaults)
	}
	// A kind with no fixed defaults has none, whatever the resources share.
	pk := func(name string) v1alpha1.DeclaredResource {
		return v1alpha1.DeclaredResource{Kind: "Package", Name: name, Spec: map[string]any{"version": "1.0"}}
	}
	if d := groupResources(builtinKind(t, "Package"), []v1alpha1.DeclaredResource{pk("a"), pk("b"), pk("c")}).Defaults; d != nil {
		t.Errorf("a kind with no fixed defaults has them: %v", d)
	}
}

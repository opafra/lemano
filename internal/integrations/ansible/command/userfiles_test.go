// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"reflect"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// TestPlanCarriesUserFiles: the user files a host sets in the inventory
// reach its temporary target file, and win over those of the store's
// copy; a host that sets none keeps the copy's.
func TestPlanCarriesUserFiles(t *testing.T) {
	stored := func(name string, uf *v1alpha1.UserFiles) v1alpha1.Target {
		return v1alpha1.Target{Metadata: v1alpha1.ObjectMeta{Name: name}, Spec: v1alpha1.TargetSpec{
			Connector: v1alpha1.ConnectorSpec{Type: "ssh", Host: name},
			Discovery: &v1alpha1.DiscoverySpec{Interval: "1h0m0s", ContentLimit: 1 << 20, UserFiles: uf}}}
	}
	inv := []ansible.Host{
		{Name: "fresh", Inventory: "fresh", Address: "fresh", UserFiles: &v1alpha1.UserFiles{Users: []string{"alice"}, Preset: false, Paths: []string{".x"}}},
		{Name: "both", Inventory: "both", Address: "both", UserFiles: &v1alpha1.UserFiles{Users: []string{"alice"}, Preset: true}},
		{Name: "kept", Inventory: "kept", Address: "kept"},
		{Name: "none", Inventory: "none", Address: "none"},
	}
	a := &app{opts: Options{ReadInventory: func(context.Context, ansible.Query, string, string) (*ansible.Result, error) {
		return &ansible.Result{Hosts: inv}, nil
	}}}
	plan, skipped, err := a.planFromInventory(t.Context(), RecordSource{}, []string{"fresh", "both", "kept", "none"},
		[]v1alpha1.Target{
			stored("both", &v1alpha1.UserFiles{Users: []string{"bob"}, Preset: true}),
			stored("kept", &v1alpha1.UserFiles{Users: []string{"bob"}, Preset: false}),
		})
	if err != nil || len(skipped) != 0 {
		t.Fatalf("plan: %v, skipped %+v", err, skipped)
	}
	got := map[string]any{}
	for _, p := range plan {
		spec := p.doc["spec"].(map[string]any)
		if d, ok := spec["discovery"].(map[string]any); ok {
			got[p.target] = d["userFiles"]
		} else {
			got[p.target] = nil
		}
	}
	want := map[string]any{
		"fresh": map[string]any{"users": []string{"alice"}, "preset": false, "paths": []string{".x"}},
		"both":  map[string]any{"users": []string{"alice"}},
		"kept":  map[string]any{"users": []string{"bob"}, "preset": false},
		"none":  nil,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("user files of the temporary targets:\n got %v\nwant %v", got, want)
	}
}

// TestStoredTargetDocKeepsUserFiles: a host the inventory does not have
// keeps the user files of its stored target.
func TestStoredTargetDocKeepsUserFiles(t *testing.T) {
	tg := v1alpha1.Target{Metadata: v1alpha1.ObjectMeta{Name: "web"}, Spec: v1alpha1.TargetSpec{
		Connector: v1alpha1.ConnectorSpec{Type: "ssh", Host: "h"},
		Discovery: &v1alpha1.DiscoverySpec{UserFiles: &v1alpha1.UserFiles{Users: []string{"alice"}, Preset: true}}}}
	doc, err := storedTargetDoc(tg)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := doc["spec"].(map[string]any)["discovery"].(map[string]any)
	if got := d["userFiles"]; !reflect.DeepEqual(got, map[string]any{"users": []string{"alice"}}) {
		t.Errorf("userFiles = %v", got)
	}
}

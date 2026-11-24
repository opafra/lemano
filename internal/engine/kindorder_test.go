// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/testutil"
)

// The order of the kinds is pinned: it is what a reader sees first.
func TestKindOrderIsPinned(t *testing.T) {
	want := []string{
		"Package", "Service", "User", "Group", "SshAuthorizedKey", "SudoRule",
		"FirewallRule", "File", "Cron", "Mount", "Swap", "Checkout", "Sysctl", "ContainerMount",
	}
	if !slices.Equal(KindOrder, want) {
		t.Errorf("KindOrder = %v, want %v", KindOrder, want)
	}
	got := []string{"Zebra", "Sysctl", "File", "Alpha", "ContainerMount", "Package"}
	slices.SortFunc(got, compareKinds)
	if want := []string{"Package", "File", "Sysctl", "ContainerMount", "Alpha", "Zebra"}; !slices.Equal(got, want) {
		t.Errorf("sorted kinds = %v, want %v", got, want)
	}
}

// state list, with the summary, and a declaration follow the order; the
// objects of a kind stay sorted by identity; without the request the
// kinds are by name.
func TestObjectsAndDeclarationFollowKindOrder(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		sysctlFile("net.core.somaxconn", "4096", "4096", "/etc/sysctl.d/10-a.conf"),
		fileWithMode("/etc/app/app.conf", "0644", []byte("a=1\n")),
		pkg("nginx", [2]string{"manual", "true"}, [2]string{"installedWithSystem", "false"}),
		pkg("curl", [2]string{"manual", "true"}, [2]string{"installedWithSystem", "false"}),
		testutil.Object{Kind: "Service", ID: "nginx.service", Fields: [][2]string{
			{"loadState", "loaded"}, {"activeState", "active"}, {"unitFileState", "enabled"},
		}},
	), contentResponse(testutil.Content{Path: "/etc/app/app.conf", Data: []byte("a=1\n")}))
	h.discoverFull(t, target("web-07", nil))

	kindsOf := func(items []v1alpha1.ObjectItem) []string {
		var out []string
		for _, it := range items {
			if len(out) == 0 || out[len(out)-1] != it.Kind {
				out = append(out, it.Kind)
			}
		}
		return out
	}
	list, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", ByKindOrder: true})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := kindsOf(list.Items), []string{"Package", "Service", "File", "Sysctl"}; !slices.Equal(got, want) {
		t.Errorf("kinds in kind order = %v, want %v", got, want)
	}
	if list.Items[0].ID != "curl" || list.Items[1].ID != "nginx" {
		t.Errorf("packages = %s, %s, want by identity", list.Items[0].ID, list.Items[1].ID)
	}
	byName, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := kindsOf(byName.Items), []string{"File", "Package", "Service", "Sysctl"}; !slices.Equal(got, want) {
		t.Errorf("kinds by name = %v, want %v", got, want)
	}

	readable, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Readable: true, ByKindOrder: true})
	if err != nil {
		t.Fatal(err)
	}
	var summaryKinds []string
	for _, k := range readable.Summary.Kinds {
		summaryKinds = append(summaryKinds, k.Kind)
	}
	if want := []string{"Package", "Service", "File", "Sysctl"}; !slices.Equal(summaryKinds, want) {
		t.Errorf("summary kinds = %v, want %v", summaryKinds, want)
	}

	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	var groups []string
	for _, g := range d.Spec.Resources {
		groups = append(groups, g.Kind)
	}
	if want := []string{"Package", "Service", "File", "Sysctl"}; !slices.Equal(groups, want) {
		t.Errorf("declaration groups = %v, want %v", groups, want)
	}
	state, err := h.eng.State(t.Context(), v1alpha1.StateRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := kindsOf(state.Items), []string{"Package", "Service", "File", "Sysctl"}; !slices.Equal(got, want) {
		t.Errorf("state --all kinds = %v, want %v", got, want)
	}
}

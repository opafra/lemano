// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/testutil"
)

func builtinKind(t *testing.T, name string) *kinds.Kind {
	t.Helper()
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, ok := set.Get(name)
	if !ok {
		t.Fatalf("no kind %s", name)
	}
	return k
}

func svc(name string, spec map[string]any, comments ...string) v1alpha1.DeclaredResource {
	return v1alpha1.DeclaredResource{Kind: "Service", Name: name, Spec: spec, Comments: comments}
}

// A value the kind fixes as a default is written once when a resource has
// it; a resource identical to the defaults is only named, any other is an
// item that holds what differs.
func TestGroupResourcesDefaultsNamesItems(t *testing.T) {
	k := builtinKind(t, "Service")
	in := []v1alpha1.DeclaredResource{
		svc("a", map[string]any{"state": "running"}),
		svc("b", map[string]any{"state": "running", "enabled": true}),
		svc("c", map[string]any{"state": "stopped", "masked": true}),
		svc("d", map[string]any{"state": "running"}),
	}
	g := groupResources(k, in)
	if diff := cmp.Diff(map[string]any{"state": "running"}, g.Defaults); diff != "" {
		t.Errorf("defaults (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"a", "d"}, g.Names); diff != "" {
		t.Errorf("names (-want +got):\n%s", diff)
	}
	if len(g.Items) != 2 || g.Items[0].Name != "b" || g.Items[1].Name != "c" {
		t.Fatalf("items = %+v", g.Items)
	}
	if diff := cmp.Diff(map[string]any{"enabled": true}, g.Items[0].Spec); diff != "" {
		t.Errorf("item b (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]any{"state": "stopped", "masked": true}, g.Items[1].Spec); diff != "" {
		t.Errorf("item c, which overrides the default (-want +got):\n%s", diff)
	}
}

// Expanding the defaults into every name and item gives back each
// resource's own declaration, field for field.
func TestGroupResourcesRoundTrip(t *testing.T) {
	k := builtinKind(t, "File")
	in := []v1alpha1.DeclaredResource{
		{Kind: "File", Name: "/etc/a", Spec: map[string]any{"owner": "root", "group": "root", "mode": "0644", "content": "x\n"}},
		{Kind: "File", Name: "/etc/b", Spec: map[string]any{"owner": "root", "group": "root", "mode": "0644", "content": "x\n"}},
		{Kind: "File", Name: "/etc/c", Spec: map[string]any{"owner": "root", "group": "adm", "mode": "0640"}, Comments: []string{"changed in generation 2, not attributed"}},
		{Kind: "File", Name: "/etc/d", Spec: map[string]any{"owner": "app", "group": "root", "mode": "0644", "source": "files/etc/d"}},
	}
	g := groupResources(k, in)
	want := map[string]map[string]any{}
	for _, r := range in {
		want[r.Name] = r.Spec
	}
	got := map[string]map[string]any{}
	for _, r := range g.Expand() {
		got[r.Name] = r.Spec
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("expanded resources (-want +got):\n%s", diff)
	}
	if _, ok := g.Defaults["content"]; ok {
		t.Error("a file's content is a default")
	}
	// The resource with a comment is an item even though little differs.
	var c *v1alpha1.DeclaredItem
	for i := range g.Items {
		if g.Items[i].Name == "/etc/c" {
			c = &g.Items[i]
		}
	}
	if c == nil || len(c.Comments) != 1 {
		t.Errorf("the resource with a comment is not an item with it: %+v", g.Items)
	}
}

// A resource declared absent takes no default and does not count towards
// one: it is an item with its own spec, and expansion gives it back.
func TestGroupResourcesAbsent(t *testing.T) {
	k := builtinKind(t, "File")
	in := []v1alpha1.DeclaredResource{
		{Kind: "File", Name: "/etc/a", Spec: map[string]any{"owner": "root", "mode": "0644"}},
		{Kind: "File", Name: "/etc/b", Spec: map[string]any{"owner": "root", "mode": "0644"}},
		{Kind: "File", Name: "/etc/gone", Spec: map[string]any{"ensure": "absent"}},
		{Kind: "File", Name: "/etc/gone2", Spec: map[string]any{"ensure": "absent"}},
		{Kind: "File", Name: "/etc/gone3", Spec: map[string]any{"ensure": "absent"}},
	}
	g := groupResources(k, in)
	if g.Defaults["owner"] != "root" || g.Defaults["mode"] != "0644" {
		t.Errorf("defaults = %v, want the two present files' owner and mode", g.Defaults)
	}
	if !slices.Equal(g.Names, []string{"/etc/a", "/etc/b"}) || len(g.Items) != 3 {
		t.Fatalf("names %v, items %+v", g.Names, g.Items)
	}
	for _, it := range g.Items {
		if diff := cmp.Diff(map[string]any{"ensure": "absent"}, it.Spec); diff != "" {
			t.Errorf("%s (-want +got):\n%s", it.Name, diff)
		}
	}
	for _, r := range g.Expand() {
		if r.Name == "/etc/gone" && len(r.Spec) != 1 {
			t.Errorf("an absent file takes defaults: %v", r.Spec)
		}
	}
}

// A declaration written from a server holds one group per kind, whose
// expansion has every resource once.
func TestDeclarationIsGroupedByKind(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		testutil.Object{Kind: "Service", ID: "a.service", Fields: [][2]string{{"loadState", "loaded"}, {"activeState", "active"}, {"unitFileState", "enabled"}}},
		testutil.Object{Kind: "Service", ID: "b.service", Fields: [][2]string{{"loadState", "loaded"}, {"activeState", "active"}, {"unitFileState", "enabled"}}},
		testutil.Object{Kind: "Service", ID: "c.service", Fields: [][2]string{{"loadState", "loaded"}, {"activeState", "failed"}, {"unitFileState", "enabled"}}},
		pkg("nginx", [2]string{"manual", "true"}, [2]string{"installedWithSystem", "false"}),
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, g := range d.Spec.Resources {
		seen[g.Kind]++
	}
	if seen["Service"] != 1 || seen["Package"] != 1 || len(seen) != 2 {
		t.Fatalf("groups = %v, want one for each kind", seen)
	}
	for _, g := range d.Spec.Resources {
		if g.Kind != "Service" {
			continue
		}
		if diff := cmp.Diff(map[string]any{"state": "running"}, g.Defaults); diff != "" || len(g.Names) != 0 {
			t.Errorf("service group = %+v", g)
		}
		if len(g.Items) != 3 || g.Items[2].Name != "c.service" || g.Items[2].Spec["state"] != "stopped" || g.Items[0].Spec["enabled"] != true {
			t.Errorf("service items = %+v", g.Items)
		}
	}
	if !strings.HasPrefix(strings.Join(d.Head, "\n"), "Declaration of the") {
		t.Errorf("head = %v", d.Head)
	}
}

// An object whose kind has nothing to declare of it (a sudoers file with
// only comments) is not written as an item with an empty spec: it is
// counted in the head under its reason, and the group has only the
// resources that remain.
func TestDeclarationCountsWhatItCannotDeclare(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		testutil.Object{Kind: "FirewallRule", ID: "ssh", Fields: [][2]string{
			{"backend", "nftables"}, {"entry", "rule"}, {"family", "ip"}, {"table", "filter"}, {"chain", "input"},
			{"expression", "tcp dport 22 accept"}, {"action", "accept"}, {"comment", "ssh"}, {"direction", "in"}, {"protocol", "tcp"}, {"port", "22"},
		}},
		testutil.Object{Kind: "SudoRule", ID: "/etc/sudoers.d/empty", Fields: [][2]string{{"entries", "0"}}},
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resources(d) {
		if r.Kind == "SudoRule" {
			t.Errorf("%s %s is written though it has nothing declarable", r.Kind, r.Name)
		}
	}
	head := strings.Join(strings.Fields(strings.Join(d.Head, " ")), " ")
	for _, want := range []string{
		"Declaration of the 1 of the 2 objects",
		"SudoRule 1: sudoers files with no entry",
	} {
		if !strings.Contains(head, want) {
			t.Errorf("head lacks %q:\n%s", want, head)
		}
	}
}

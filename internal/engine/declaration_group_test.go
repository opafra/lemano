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

// A field every resource sets, to one value that at least two share, is
// written once as a default; a resource identical to the defaults is
// only named, any other is an item that holds what differs.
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

// A value is a default when more than half of the resources set the field
// to it, and at least two do. A resource that lacks the field writes null,
// which removes the default, and expansion gives back what it declared.
func TestGroupResourcesMajorityAndNull(t *testing.T) {
	k := builtinKind(t, "Service")
	in := []v1alpha1.DeclaredResource{
		svc("a", map[string]any{"state": "running", "enabled": true}),
		svc("b", map[string]any{"state": "running", "enabled": true}),
		svc("c", map[string]any{"state": "stopped"}),
	}
	g := groupResources(k, in)
	if g.Defaults["state"] != "running" || g.Defaults["enabled"] != true {
		t.Errorf("defaults = %v, want state running and enabled true (two of three)", g.Defaults)
	}
	if len(g.Items) != 1 || g.Items[0].Name != "c" {
		t.Fatalf("items = %+v", g.Items)
	}
	spec := g.Items[0].Spec
	if v, ok := spec["enabled"]; !ok || v != nil || spec["state"] != "stopped" {
		t.Errorf("item c = %v, want state stopped and enabled null", spec)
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

	one := groupResources(k, []v1alpha1.DeclaredResource{svc("a", map[string]any{"state": "running"})})
	if one.Defaults != nil || len(one.Names) != 0 || len(one.Items) != 1 {
		t.Errorf("a group of one has defaults or names: %+v", one)
	}
	for name, in := range map[string][]v1alpha1.DeclaredResource{
		"a value shared by one resource": {svc("a", map[string]any{"state": "running"}), svc("b", map[string]any{"state": "stopped"}), svc("c", map[string]any{"state": "failed"})},
		"half of the resources":          {svc("a", map[string]any{"state": "running"}), svc("b", map[string]any{"state": "running"}), svc("c", map[string]any{"state": "stopped"}), svc("d", map[string]any{"state": "stopped"})},
	} {
		if d := groupResources(k, in).Defaults; d != nil {
			t.Errorf("%s is a default: %v", name, d)
		}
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
		if g.Defaults["state"] != "running" || g.Defaults["enabled"] != true || !slices.Equal(g.Names, []string{"a.service", "b.service"}) {
			t.Errorf("service group = %+v", g)
		}
		if len(g.Items) != 1 || g.Items[0].Name != "c.service" || g.Items[0].Spec["state"] != "stopped" {
			t.Errorf("service items = %+v", g.Items)
		}
	}
	if !strings.HasPrefix(strings.Join(d.Head, "\n"), "Declaration of the") {
		t.Errorf("head = %v", d.Head)
	}
}

// An object whose kind cannot express it (a default policy, which a rule
// does not declare; a sudoers file of several rules) is not written as an
// item with an empty spec: it is counted in the head under its reason, and
// the group's defaults come from the resources that remain.
func TestDeclarationCountsWhatItCannotDeclare(t *testing.T) {
	fwRule := func(chain, expression, comment string) testutil.Object {
		return testutil.Object{Kind: "FirewallRule", ID: comment, Fields: [][2]string{
			{"backend", "nftables"}, {"entry", "rule"}, {"family", "ip"}, {"table", "filter"}, {"chain", chain},
			{"expression", expression}, {"action", "accept"}, {"comment", comment},
		}}
	}
	policy := func(chain string) testutil.Object {
		return testutil.Object{Kind: "FirewallRule", ID: "ip/filter/" + chain + "/", Fields: [][2]string{
			{"backend", "nftables"}, {"entry", "policy"}, {"family", "ip"}, {"table", "filter"}, {"chain", chain}, {"policy", "accept"},
		}}
	}
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		fwRule("input", "tcp dport 22", "ssh"),
		fwRule("input", "tcp dport 80", "http"),
		policy("input"), policy("forward"), policy("output"),
		testutil.Object{Kind: "SudoRule", ID: "/etc/sudoers", Fields: [][2]string{
			{"entries", "2"}, {"rules.0.users.0", "root"}, {"rules.0.hosts.0", "ALL"}, {"rules.0.nopasswd", "false"}, {"rules.0.commands.0", "ALL"},
			{"rules.1.users.0", "alice"}, {"rules.1.hosts.0", "ALL"}, {"rules.1.nopasswd", "false"}, {"rules.1.commands.0", "ALL"},
		}},
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resources(d) {
		if r.Kind == "SudoRule" || strings.HasSuffix(r.Name, "/") {
			t.Errorf("%s %s is written though it has nothing declarable", r.Kind, r.Name)
		}
	}
	for _, g := range d.Spec.Resources {
		if g.Kind != "FirewallRule" {
			continue
		}
		if len(g.Items)+len(g.Names) != 2 || g.Defaults["action"] != "accept" {
			t.Errorf("firewall group = %+v, want the two rules with action accept as a default", g)
		}
		for _, it := range g.Items {
			for f, v := range it.Spec {
				if v == nil {
					t.Errorf("%s writes %s: null, for a resource that is not there", it.Name, f)
				}
			}
		}
	}
	head := strings.Join(strings.Fields(strings.Join(d.Head, " ")), " ")
	for _, want := range []string{
		"Declaration of the 2 of the 6 objects",
		"FirewallRule 3: default policies of chains, directions and zones, which a rule does not declare",
		"SudoRule 1: sudoers files with more than one rule",
	} {
		if !strings.Contains(head, want) {
			t.Errorf("head lacks %q:\n%s", want, head)
		}
	}
	if l := readableObjects(t, h, "FirewallRule"); len(l.Items) != 5 {
		t.Errorf("state lists %d firewall objects, want all 5", len(l.Items))
	}
}

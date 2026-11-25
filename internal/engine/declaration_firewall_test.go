// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/testutil"
)

func fwObject(id string, fields ...[2]string) testutil.Object {
	return testutil.Object{Kind: "FirewallRule", ID: id, Fields: fields}
}

// A default policy is a resource of its own, saying what is done with the
// traffic no rule matches: for a base chain by its hook, for ufw by its
// direction, for a firewalld zone by its target.
func TestDeclarationWritesDefaultPolicies(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		fwObject("inet/filter/input/", [2]string{"backend", "nftables"}, [2]string{"entry", "policy"}, [2]string{"family", "inet"},
			[2]string{"table", "filter"}, [2]string{"chain", "input"}, [2]string{"hook", "input"}, [2]string{"chainType", "filter"}, [2]string{"policy", "drop"}),
		fwObject("inet/filter/forward/", [2]string{"backend", "nftables"}, [2]string{"entry", "policy"}, [2]string{"family", "inet"},
			[2]string{"table", "filter"}, [2]string{"chain", "forward"}, [2]string{"hook", "forward"}, [2]string{"chainType", "filter"}, [2]string{"policy", "accept"}),
		fwObject("inet/nat/pre/", [2]string{"backend", "nftables"}, [2]string{"entry", "policy"}, [2]string{"family", "inet"},
			[2]string{"table", "nat"}, [2]string{"chain", "pre"}, [2]string{"hook", "prerouting"}, [2]string{"chainType", "nat"}, [2]string{"policy", "accept"}),
		fwObject("ufw/incoming/", [2]string{"backend", "ufw"}, [2]string{"entry", "policy"}, [2]string{"chain", "incoming"}, [2]string{"policy", "drop"}),
		fwObject("ufw/outgoing/", [2]string{"backend", "ufw"}, [2]string{"entry", "policy"}, [2]string{"chain", "outgoing"}, [2]string{"policy", "accept"}),
		fwObject("ufw/routed/", [2]string{"backend", "ufw"}, [2]string{"entry", "policy"}, [2]string{"chain", "routed"}, [2]string{"policy", "reject"}),
		fwObject("firewalld/public/", [2]string{"backend", "firewalld"}, [2]string{"entry", "policy"}, [2]string{"zone", "public"}, [2]string{"policy", "default"}),
		fwObject("firewalld/drop/", [2]string{"backend", "firewalld"}, [2]string{"entry", "policy"}, [2]string{"zone", "drop"}, [2]string{"policy", "drop"}),
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]map[string]any{
		"inet/filter/input/":   {"backend": "nftables", "policy": "drop", "direction": "in"},
		"inet/filter/forward/": {"backend": "nftables", "policy": "accept", "direction": "forward"},
		"ufw/incoming/":        {"backend": "ufw", "policy": "drop", "direction": "in"},
		"ufw/outgoing/":        {"backend": "ufw", "policy": "accept", "direction": "out"},
		"ufw/routed/":          {"backend": "ufw", "policy": "reject", "direction": "forward"},
		"firewalld/public/":    {"backend": "firewalld", "policy": "default", "zone": "public"},
		"firewalld/drop/":      {"backend": "firewalld", "policy": "drop", "zone": "drop"},
	} {
		got := resourceOf(t, d, "FirewallRule", id)
		if diff := cmp.Diff(want, got.Spec); diff != "" {
			t.Errorf("%s (-want +got):\n%s", id, diff)
		}
		if len(got.Comments) != 0 {
			t.Errorf("%s: comments = %v", id, got.Comments)
		}
	}
	// An accept policy of a nat chain is the default: counted, not declared.
	for _, r := range resources(d) {
		if r.Name == "inet/nat/pre/" {
			t.Errorf("the default policy of a nat chain is declared: %v", r.Spec)
		}
	}
	if head := strings.Join(strings.Fields(strings.Join(d.Head, " ")), " "); !strings.Contains(head, "FirewallRule 1: nat and route chains at the default policy accept") || strings.Contains(head, "default policies") {
		t.Errorf("head = %q", head)
	}
}

// A rule the tuple says whole is declared by it, with its action (a ufw
// limit included); a ufw rule by the fields of ufw's own command, whatever
// it names; any other by its expression and its action, so that what it
// matches is not lost.
func TestDeclarationWritesRulesTheTupleCannotSay(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		fwObject("in/tcp/2222/", [2]string{"backend", "ufw"}, [2]string{"entry", "rule"}, [2]string{"expression", "limit tcp 2222 0.0.0.0/0 any 0.0.0.0/0 in"},
			[2]string{"action", "limit"}, [2]string{"direction", "in"}, [2]string{"protocol", "tcp"}, [2]string{"port", "2222"}),
		fwObject("ufw/rules/85c39ac11f63", [2]string{"backend", "ufw"}, [2]string{"entry", "rule"}, [2]string{"expression", "allow any any 0.0.0.0/0 any 0.0.0.0/0 in_lo"},
			[2]string{"action", "accept"}, [2]string{"direction", "in"}, [2]string{"interface", "lo"}),
		fwObject("ufw/rules/ab399cdd19ff", [2]string{"backend", "ufw"}, [2]string{"entry", "rule"},
			[2]string{"expression", "route:allow tcp 80 10.1.0.0/16 any 0.0.0.0/0 in_eth0!out_eth1"},
			[2]string{"action", "accept"}, [2]string{"direction", "forward"}, [2]string{"protocol", "tcp"}, [2]string{"port", "80"},
			[2]string{"source", "10.1.0.0/16"}, [2]string{"route", "true"}, [2]string{"interfaceIn", "eth0"}, [2]string{"interfaceOut", "eth1"}),
		fwObject("inet/filter/input/889af83b6763", [2]string{"backend", "nftables"}, [2]string{"entry", "rule"},
			[2]string{"expression", "meta iifname lo accept"}, [2]string{"action", "accept"}),
		fwObject("inet/filter/input/8b60995bfcea", [2]string{"backend", "nftables"}, [2]string{"entry", "rule"},
			[2]string{"expression", "tcp dport 22 jump input_extra"}, [2]string{"action", "jump"}, [2]string{"comment", "to extra"}),
		fwObject("firewalld/external/ef21b5592240", [2]string{"backend", "firewalld"}, [2]string{"entry", "rule"}, [2]string{"expression", "masquerade"}),
		fwObject("inet/filter/input/aaaaaaaaaaaa", [2]string{"backend", "nftables"}, [2]string{"entry", "rule"},
			[2]string{"expression", `log(prefix=token=Zk39fj20xLw9 ) drop`}, [2]string{"action", "drop"}),
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]map[string]any{
		"in/tcp/2222/":           {"backend": "ufw", "action": "limit", "direction": "in", "protocol": "tcp", "port": "2222"},
		"ufw/rules/85c39ac11f63": {"backend": "ufw", "action": "accept", "direction": "in", "interface": "lo"},
		"ufw/rules/ab399cdd19ff": {"backend": "ufw", "action": "accept", "route": true, "interfaceIn": "eth0", "interfaceOut": "eth1",
			"protocol": "tcp", "port": "80", "source": "10.1.0.0/16"},
		"inet/filter/input/889af83b6763":  {"backend": "nftables", "action": "accept", "expression": "meta iifname lo accept"},
		"inet/filter/input/8b60995bfcea":  {"backend": "nftables", "action": "jump", "expression": "tcp dport 22 jump input_extra", "comment": "to extra"},
		"firewalld/external/ef21b5592240": {"backend": "firewalld", "expression": "masquerade"},
	} {
		got := resourceOf(t, d, "FirewallRule", id)
		if diff := cmp.Diff(want, got.Spec); diff != "" {
			t.Errorf("%s (-want +got):\n%s", id, diff)
		}
	}
	// An expression that looks like it holds a secret is left out and
	// named, without its text.
	leaky := resourceOf(t, d, "FirewallRule", "inet/filter/input/aaaaaaaaaaaa")
	if _, ok := leaky.Spec["expression"]; ok {
		t.Errorf("an expression that looks like a secret is written: %v", leaky.Spec)
	}
	if got := strings.Join(leaky.Comments, "\n"); !strings.Contains(got, "expression left out: it looks like it holds a secret: ") || strings.Contains(got, "Zk39") {
		t.Errorf("comments = %q", got)
	}
}

// A ufw rule is declared by readable fields, never by the tuple text ufw
// stores: an interface, a routed pair of interfaces, an application
// profile, a source port, logging.
func TestDeclarationWritesUfwRulesByFields(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		fwObject("ufw/rules/aaaaaaaaaaaa", [2]string{"backend", "ufw"}, [2]string{"entry", "rule"}, [2]string{"expression", "allow tcp 22 0.0.0.0/0 any 0.0.0.0/0 OpenSSH - in"},
			[2]string{"action", "accept"}, [2]string{"direction", "in"}, [2]string{"protocol", "tcp"}, [2]string{"port", "22"}, [2]string{"application", "OpenSSH"}),
		fwObject("ufw/rules/bbbbbbbbbbbb", [2]string{"backend", "ufw"}, [2]string{"entry", "rule"}, [2]string{"expression", "deny_log udp 53 0.0.0.0/0 5353 192.0.2.7 in_eth1"},
			[2]string{"action", "drop"}, [2]string{"direction", "in"}, [2]string{"protocol", "udp"}, [2]string{"port", "53"}, [2]string{"sourcePort", "5353"},
			[2]string{"source", "192.0.2.7"}, [2]string{"interface", "eth1"}, [2]string{"log", "true"}),
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]map[string]any{
		"ufw/rules/aaaaaaaaaaaa": {"backend": "ufw", "action": "accept", "direction": "in", "application": "OpenSSH"},
		"ufw/rules/bbbbbbbbbbbb": {"backend": "ufw", "action": "drop", "direction": "in", "protocol": "udp", "port": "53", "sourcePort": "5353",
			"source": "192.0.2.7", "interface": "eth1", "log": true},
	} {
		if diff := cmp.Diff(want, resourceOf(t, d, "FirewallRule", id).Spec); diff != "" {
			t.Errorf("%s (-want +got):\n%s", id, diff)
		}
	}
}

func zoneObjects(zone, inUse string, services ...string) []testutil.Object {
	fields := func(more ...[2]string) [][2]string {
		f := [][2]string{{"backend", "firewalld"}, {"zone", zone}}
		if inUse != "" {
			f = append(f, [2]string{"zoneInUse", inUse})
		}
		return append(f, more...)
	}
	out := []testutil.Object{fwObject("firewalld/"+zone+"/", fields([2]string{"entry", "policy"}, [2]string{"policy", "default"})...)}
	for _, svc := range services {
		out = append(out, fwObject("firewalld/"+zone+"/"+svc, fields([2]string{"entry", "rule"}, [2]string{"expression", "service " + svc}, [2]string{"action", "accept"})...))
	}
	return out
}

// A firewalld zone is declared when it is in use (the default zone, bound
// to an interface or a source, or with a file of its own); a zone as
// firewalld ships it is counted, with the number of its policies and
// rules; a record that does not say whether a zone is in use is declared.
func TestDeclarationCountsZonesNotInUse(t *testing.T) {
	var objects []testutil.Object
	objects = append(objects, zoneObjects("public", "true", "ssh", "cockpit")...)
	objects = append(objects, zoneObjects("home", "false", "ssh", "mdns", "samba-client")...)
	objects = append(objects, zoneObjects("work", "false", "ssh")...)
	objects = append(objects, zoneObjects("custom", "true", "https")...)
	objects = append(objects, zoneObjects("old", "", "ssh")...)
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(objects...))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, r := range resources(d) {
		if r.Kind == "FirewallRule" {
			declared[strings.SplitN(r.Name, "/", 3)[1]] = true
		}
	}
	if !declared["public"] || !declared["custom"] || !declared["old"] || declared["home"] || declared["work"] {
		t.Errorf("declared zones = %v, want public, custom and old, not home and work", declared)
	}
	if got := resourceOf(t, d, "FirewallRule", "firewalld/public/").Spec["zone"]; got != "public" {
		t.Errorf("the policy of public = %v", got)
	}
	// Two zones, 1+3 and 1+1 objects.
	if head := strings.Join(strings.Fields(strings.Join(d.Head, " ")), " "); !strings.Contains(head, "FirewallRule 6: zones as firewalld ships them, not in use") {
		t.Errorf("head = %q", head)
	}
}

// The rules and chains firewalld writes into its own nftables table come
// from its zones: counted, not declared.
func TestDeclarationCountsFirewalldsOwnTable(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		fwObject("inet/firewalld/filter_INPUT/", [2]string{"backend", "nftables"}, [2]string{"entry", "policy"}, [2]string{"table", "firewalld"},
			[2]string{"chain", "filter_INPUT"}, [2]string{"hook", "input"}, [2]string{"chainType", "filter"}, [2]string{"policy", "accept"}),
		fwObject("inet/firewalld/filter_INPUT/6621b60bb631", [2]string{"backend", "nftables"}, [2]string{"entry", "rule"}, [2]string{"table", "firewalld"},
			[2]string{"chain", "filter_INPUT"}, [2]string{"expression", "jump filter_INPUT_ZONES"}, [2]string{"action", "jump"}),
		fwObject("inet/filter/input/", [2]string{"backend", "nftables"}, [2]string{"entry", "policy"}, [2]string{"table", "filter"},
			[2]string{"chain", "input"}, [2]string{"hook", "input"}, [2]string{"chainType", "filter"}, [2]string{"policy", "accept"}),
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resources(d) {
		if strings.Contains(r.Name, "/firewalld/") {
			t.Errorf("an object of firewalld's own table is declared: %s", r.Name)
		}
	}
	// A filter chain of the administrator keeps its accept policy declared.
	if got := resourceOf(t, d, "FirewallRule", "inet/filter/input/").Spec["policy"]; got != "accept" {
		t.Errorf("policy of the filter chain = %v", got)
	}
	if head := strings.Join(strings.Fields(strings.Join(d.Head, " ")), " "); !strings.Contains(head, "FirewallRule 2: rules and chains of firewalld's own table") {
		t.Errorf("head = %q", head)
	}
}

// An object that differs from the baseline is never counted away: a rule
// of firewalld's own table and an entry of a zone that is not in use are
// declared, with the comment that says when they changed, and counted
// when nothing changed them.
func TestDeclarationDoesNotCountAwayWhatChanged(t *testing.T) {
	table := func(chain string) testutil.Object {
		return fwObject("inet/firewalld/"+chain+"/6621b60bb631", [2]string{"backend", "nftables"}, [2]string{"entry", "rule"}, [2]string{"table", "firewalld"},
			[2]string{"chain", chain}, [2]string{"expression", "jump " + chain + "_ZONES"}, [2]string{"action", "jump"})
	}
	before := append(zoneObjects("home", "false", "ssh"), table("filter_INPUT"))
	after := append(append(zoneObjects("home", "false", "ssh", "mdns"), table("filter_INPUT")), table("filter_FORWARD"))
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(before...), inventory(after...))
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"}); err != nil {
		t.Fatal(err)
	}
	h.discoverFull(t, tg)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"inet/firewalld/filter_FORWARD/6621b60bb631", "firewalld/home/mdns"} {
		r := resourceOf(t, d, "FirewallRule", name)
		if len(r.Comments) == 0 || !strings.HasPrefix(r.Comments[0], "added in generation 1") || len(r.Spec) == 0 {
			t.Errorf("%s: spec %v, comments %v, want it declared with the comment of its change", name, r.Spec, r.Comments)
		}
	}
	for _, r := range resources(d) {
		if r.Name == "inet/firewalld/filter_INPUT/6621b60bb631" || r.Name == "firewalld/home/ssh" || r.Name == "firewalld/home/" {
			t.Errorf("%s did not change and is declared", r.Name)
		}
	}
	if head := strings.Join(strings.Fields(strings.Join(d.Head, " ")), " "); !strings.Contains(head, "FirewallRule 1: rules and chains of firewalld's own table") || !strings.Contains(head, "FirewallRule 2: zones as firewalld ships them") {
		t.Errorf("head = %q", head)
	}
}

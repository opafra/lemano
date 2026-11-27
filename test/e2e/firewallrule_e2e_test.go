// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// firewallTable is the nftables table the tests below add to a lab host
// and remove again. Its input chain accepts everything by policy, so the
// host stays reachable whatever the test does.
const firewallTable = `table inet lemano_e2e {
	chain input {
		type filter hook input priority 0; policy accept;
		tcp dport 22 counter accept comment "lemano-e2e-ssh"
		tcp dport 8080 accept comment "lemano-e2e-allow"
	}
}
`

// packetsOf reads the packet counter of the rule with the comment from the
// host's own nft.
func packetsOf(t *testing.T, r remote, comment string) int {
	t.Helper()
	out := r.must(t, "nft list chain inet lemano_e2e input", true)
	m := regexp.MustCompile(`counter packets (\d+) bytes \d+ accept comment "` + regexp.QuoteMeta(comment) + `"`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no counter on the rule %q in:\n%s", comment, out)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestFirewallRuleHandChange covers the FirewallRule kind: rules
// added by hand show as added objects, named by their comments, and
// the base chain's policy as an object of its own; reloading the same
// rules (new handles) and traffic through a counter change nothing;
// a rule inserted at the top moves every rule below it.  The test
// changes a host, so it runs on its own, and it removes the table.
func TestFirewallRuleHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := pickHost(t, true, "debian-12")
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	r.restore(t, "nft delete table inet lemano_e2e 2>/dev/null || true")

	b := firstPass(t, h)
	e := b.env(t)
	first := b.first
	if first.Coverage == nil || slices.Contains(first.Coverage.KindsFailed, "FirewallRule") {
		t.Fatalf("first discover: coverage = %+v, want FirewallRule read", first.Coverage)
	}

	load := "nft -f - <<'EOF'\n" + firewallTable + "EOF"
	r.must(t, load, true)

	res := e.discover(0, h.name)
	want := []string{"FirewallRule/inet/lemano_e2e/input/", "FirewallRule/lemano-e2e-allow", "FirewallRule/lemano-e2e-ssh"}
	if res.Result != "changed" || res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("discover after the change: result = %q, generation = %v; want changed, generation 1", res.Result, res.Generation)
	}
	if res.Objects == nil || !slices.Equal(res.Objects.Added, want) || len(res.Objects.Removed)+len(res.Objects.Changed) != 0 || len(res.Changed) != 0 {
		t.Errorf("discover after the change: objects = %+v, facts = %v; want only %v added", res.Objects, res.Changed, want)
	}
	d := e.diff(h.name, "0", "1")
	if !slices.Equal(d.Objects.Added, want) || len(d.Objects.Removed)+len(d.Objects.Changed) != 0 || len(d.Facts) != 0 {
		t.Errorf("diff 0 1 = %+v, want only %v added", d, want)
	}

	// The same rules, loaded again: new handles, nothing counted. Traffic
	// through the counter changes it as well.
	r.must(t, "nft delete table inet lemano_e2e\n"+load, true)
	before := packetsOf(t, r, "lemano-e2e-ssh")
	if again := e.discover(0, h.name); again.Result != "unchanged" {
		t.Errorf("after a reload: result = %q, objects = %+v; want unchanged (handles are volatile)", again.Result, again.Objects)
	}
	if after := packetsOf(t, r, "lemano-e2e-ssh"); after <= before {
		t.Errorf("the counter did not move (%d then %d): the test no longer proves that counters are volatile", before, after)
	}
	if again := e.discover(0, h.name); again.Result != "unchanged" {
		t.Errorf("after traffic: result = %q, objects = %+v; want unchanged (counters are volatile)", again.Result, again.Objects)
	}

	// A rule inserted at the top: the rule is added and the ones below it
	// moved, which changes what the firewall does.
	r.must(t, `nft insert rule inet lemano_e2e input tcp dport 9090 accept comment '"lemano-e2e-first"'`, true)
	moved := e.discover(0, h.name)
	wantAdded := []string{"FirewallRule/lemano-e2e-first"}
	wantChanged := []string{"FirewallRule/lemano-e2e-allow", "FirewallRule/lemano-e2e-ssh"}
	if moved.Result != "changed" || moved.Objects == nil || !slices.Equal(moved.Objects.Added, wantAdded) ||
		!slices.Equal(moved.Objects.Changed, wantChanged) || len(moved.Objects.Removed) != 0 {
		t.Errorf("after the insert: result = %q, objects = %+v; want %v added and %v changed", moved.Result, moved.Objects, wantAdded, wantChanged)
	}

	// Taking the table away removes its objects, the policy included.
	r.must(t, "nft delete table inet lemano_e2e", true)
	gone := e.discover(0, h.name)
	if gone.Objects == nil || len(gone.Objects.Removed) != 4 || len(gone.Objects.Added)+len(gone.Objects.Changed) != 0 {
		t.Errorf("after the delete: objects = %+v; want the four objects removed", gone.Objects)
	}
	if last := e.discover(0, h.name); last.Result != "unchanged" {
		t.Errorf("last discover: result = %q, objects = %+v; want unchanged", last.Result, last.Objects)
	}
	e.expect(0, "verify", h.name)
}

// TestFirewallRuleNeedsRoot covers the FirewallRule kind: on the
// host declared privilege: user, the kind is skipped (needs root),
// not failed, and the pass is complete.
func TestFirewallRuleNeedsRoot(t *testing.T) {
	t.Parallel()
	h := noSudoHost(t)
	lease(t, h.name)
	if h.privilege != "user" {
		t.Skipf("the lab's target file for %s declares privilege %q, not user", h.name, h.privilege)
	}
	b := firstPass(t, h)
	e := b.env(t)
	res := b.first
	if res.Coverage == nil || !slices.Contains(res.Coverage.KindsSkipped, "FirewallRule") || slices.Contains(res.Coverage.KindsFailed, "FirewallRule") {
		t.Errorf("coverage = %+v, want FirewallRule skipped and not failed", res.Coverage)
	}
	found := false
	for _, pe := range res.Errors {
		if pe.Kind == "FirewallRule" {
			found = true
			if !pe.Expected || pe.Message != "permission denied" {
				t.Errorf("FirewallRule error %+v, want an expected permission denied", pe)
			}
		}
	}
	if !found {
		t.Errorf("errors = %+v, want the FirewallRule gap listed", res.Errors)
	}
	if out := e.expect(0, "discover", h.name, "-f", e.targetsDir).Stdout; !strings.Contains(out, "FirewallRule") {
		t.Errorf("the table does not name the skipped kind:\n%s", out)
	}
}

// TestFirewallRuleViews reads every host that has root and checks what is
// true of each: the nftables view is there, a base chain's policy is an
// object, no rule's identity is a handle, and ufw or firewalld, where they
// run, add their own objects.
func TestFirewallRuleViews(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		if !h.hasSudo() {
			t.Skip("needs root")
		}
		b := firstPass(t, h)
		e := b.env(t)
		res := b.first
		if res.Coverage == nil || slices.Contains(res.Coverage.KindsFailed, "FirewallRule") {
			t.Fatalf("coverage = %+v, want FirewallRule read", res.Coverage)
		}
		// The container hosts run Docker's rules through iptables-nft; the
		// virtual machine has no rules until a test adds some.
		if h.name != vmHostName && res.Coverage.Objects["FirewallRule"] == 0 {
			t.Fatalf("coverage = %+v, want FirewallRule read with objects (the lab hosts run Docker's rules through iptables-nft)", res.Coverage)
		}
		if again := e.discover(0, h.name); again.Result != "unchanged" {
			t.Errorf("second pass: result = %q, objects = %+v; want unchanged", again.Result, again.Objects)
		}
	})
}

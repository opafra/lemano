// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestSysctlHandChange covers the Sysctl kind: a kernel
// parameter changed by hand writes generation 1, and diff lists
// exactly that object as changed. The parameter belongs to the
// container's own network namespace and moves no other parameter
// (unlike net.ipv4.ip_forward, which also sets every interface's
// forwarding). The test changes a host, so it runs on its own,
// and it puts the value back.
func TestSysctlHandChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := pickHost(t, true, "debian-12")
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	const key = "net.ipv4.tcp_keepalive_time"
	original := strings.TrimSpace(r.must(t, "sysctl -n "+key, true))
	changed := "7300"
	if original == changed {
		changed = "7200"
	}

	b := firstPass(t, h)
	e := b.env(t)
	first := b.first
	if first.Coverage == nil || first.Coverage.Objects["Sysctl"] == 0 {
		t.Fatalf("first discover: coverage = %+v, want Sysctl objects", first.Coverage)
	}

	r.restore(t, "sysctl -q -w "+key+"="+original)
	r.must(t, "sysctl -q -w "+key+"="+changed, true)

	res := e.discover(0, h.name)
	if res.Result != "changed" || res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("discover after the change: result = %q, generation = %v; want changed, generation 1", res.Result, res.Generation)
	}
	want := []string{"Sysctl/" + key}
	if res.Objects == nil || !slices.Equal(res.Objects.Changed, want) || len(res.Objects.Added)+len(res.Objects.Removed) != 0 || len(res.Changed) != 0 {
		t.Errorf("discover after the change: objects = %+v, facts = %v; want only %s changed", res.Objects, res.Changed, want[0])
	}

	d := e.diff(h.name, "0", "1")
	if !slices.Equal(d.Objects.Changed, want) || len(d.Objects.Added)+len(d.Objects.Removed) != 0 || len(d.Facts) != 0 {
		t.Errorf("diff 0 1 = %+v, want only %s changed", d, want[0])
	}
	if human := e.expect(0, "diff", h.name, "0", "1"); !strings.Contains(human.Stdout, "~ Sysctl/"+key) {
		t.Errorf("the diff should list the parameter as changed:\n%s", human.Stdout)
	}

	// Nothing else moves: a third pass writes nothing.
	if again := e.discover(0, h.name); again.Result != "unchanged" {
		t.Errorf("third discover: result = %q, objects = %+v; want unchanged", again.Result, again.Objects)
	}
	e.expect(0, "verify", h.name)
}

// TestSysctlUserNamespace covers a lab host in a user namespace: its first
// pass is complete and lists the host's kernel parameters as hostKernel.
// Skipped on a lab without one.
func TestSysctlUserNamespace(t *testing.T) {
	t.Parallel()
	h := pickHost(t, true, "debian-13")
	lease(t, h.name)
	r := newRemote(t, h)
	if strings.Join(strings.Fields(r.must(t, "cat /proc/self/uid_map", false)), " ") == "0 0 4294967295" {
		t.Skip("the lab's hosts are not in a user namespace")
	}

	b := firstPass(t, h)
	if b.code != 0 || b.first.Result == "partial" {
		t.Fatalf("first discover: exit %d, result %q, errors %+v; want a complete pass", b.code, b.first.Result, b.first.Errors)
	}
	var host []string
	for _, e := range b.first.Errors {
		if e.Kind != "Sysctl" {
			continue
		}
		if e.Reason != "hostKernel" || !e.Accepted {
			t.Errorf("Sysctl error %+v: want reason hostKernel, accepted", e)
		}
		host = append(host, e.Scope)
	}
	if len(host) == 0 {
		t.Fatalf("first discover: no parameter listed as hostKernel; errors %+v", b.first.Errors)
	}
	t.Logf("parameters of the host's kernel: %s", strings.Join(host, ", "))
}

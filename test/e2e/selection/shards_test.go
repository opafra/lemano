// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// TestShardsCoverTheTable: every test of the table runs in exactly one
// shard (or, when it goes over every host, in each iterating shard), so a
// new test cannot fall outside every shard, and no shard names a test that
// does not exist.
func TestShardsCoverTheTable(t *testing.T) {
	inTable := map[string]bool{}
	for _, e := range Table {
		inTable[e.Name] = true
	}
	placed := map[string]string{}
	for _, s := range Shards {
		for _, name := range s.Tests {
			if !inTable[name] {
				t.Errorf("shard %s lists %s, which the table does not have", s.Name, name)
			}
			if other, ok := placed[name]; ok {
				t.Errorf("%s is in the shards %s and %s", name, other, s.Name)
			}
			placed[name] = s.Name
		}
	}
	for _, name := range EveryHost {
		if !inTable[name] {
			t.Errorf("EveryHost lists %s, which the table does not have", name)
		}
		if other, ok := placed[name]; ok {
			t.Errorf("%s is in EveryHost and in the shard %s", name, other)
		}
		placed[name] = "every iterating shard"
	}
	for _, e := range Table {
		_, ok := placed[e.Name]
		switch {
		case e.Labels&VM != 0 && ok:
			t.Errorf("%s needs the virtual machine and is in the shard %s of the container lab", e.Name, placed[e.Name])
		case e.Labels&VM == 0 && !ok:
			t.Errorf("%s is in no shard: add it to test/e2e/selection/shards.go, in the shard that starts the hosts it names", e.Name)
		}
	}
}

// TestShardsStartTheHostsTheirTestsName: a test needs the hosts its code
// names, and the shard it runs in starts them. The hosts are found by
// reading the tests' code, so the lease a test takes and the host it then
// reaches cannot drift apart from the shard's list unnoticed.
func TestShardsStartTheHostsTheirTestsName(t *testing.T) {
	root := testRoot(t)
	hosts := composeHosts(t, root)
	use := testHosts(t, root, hosts)

	started := map[string]bool{}
	for _, s := range Shards {
		for _, h := range s.Hosts {
			if !slices.Contains(hosts, h) {
				t.Errorf("shard %s starts %s, which lab/compose.yaml does not have", s.Name, h)
			}
			started[h] = true
		}
		hasBase := false
		for _, h := range s.Hosts {
			hasBase = hasBase || slices.Contains(baseHosts, h)
		}
		for _, name := range s.Tests {
			u, ok := use[name]
			if !ok {
				continue // reported by TestShardsCoverTheTable
			}
			for _, h := range u.Hosts {
				if !slices.Contains(s.Hosts, h) {
					t.Errorf("shard %s runs %s, which names the host %s that the shard does not start", s.Name, name, h)
				}
			}
			if len(u.Hosts) == 0 && !hasBase {
				t.Errorf("shard %s runs %s, which names no host and so may pick one of the lab's: the shard starts none of them", s.Name, name)
			}
		}
	}
	for _, h := range hosts {
		if !started[h] {
			t.Errorf("no shard starts %s", h)
		}
	}

	// The tests that go over the lab's hosts are those in EveryHost, or
	// take a lease on all of them and no more (leaseOnly).
	for name, u := range use {
		inTable, vm := false, false
		for _, e := range Table {
			if e.Name == name {
				inTable, vm = true, e.Labels&VM != 0
			}
		}
		// A test of the virtual machine's tier looks for its one host in
		// the lab's target files and belongs to no shard.
		if !inTable || vm {
			continue
		}
		switch {
		case u.Iterates && !slices.Contains(EveryHost, name) && !slices.Contains(leaseOnly, name):
			t.Errorf("%s goes over the lab's hosts: add it to EveryHost (or to leaseOnly when it only leases them)", name)
		case !u.Iterates && slices.Contains(EveryHost, name):
			t.Errorf("%s is in EveryHost but does not go over the lab's hosts", name)
		case slices.Contains(leaseOnly, name) && slices.Contains(EveryHost, name):
			t.Errorf("%s is in both EveryHost and leaseOnly", name)
		}
	}
}

// TestIteratingShardsCoverEachBaseHostOnce: the tests that go over the
// lab's hosts run on every host with a target file, and on each once.
func TestIteratingShardsCoverEachBaseHostOnce(t *testing.T) {
	count := map[string]int{}
	for _, s := range Shards {
		if !s.Iterating {
			continue
		}
		for _, h := range s.Hosts {
			count[h]++
		}
	}
	for _, h := range baseHosts {
		if count[h] != 1 {
			t.Errorf("%s is started by %d iterating shards, want 1", h, count[h])
		}
	}
	for h, n := range count {
		if !slices.Contains(baseHosts, h) {
			t.Errorf("an iterating shard starts %s, which has no target file of its own (%d)", h, n)
		}
	}
}

func TestShardPatternAndNames(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Shards {
		if seen[s.Name] || strings.ContainsAny(s.Name, " /|") {
			t.Errorf("shard name %q is repeated or not a plain word", s.Name)
		}
		seen[s.Name] = true
		if len(s.RunTests()) == 0 {
			t.Errorf("shard %s runs no test", s.Name)
		}
		if !strings.HasPrefix(s.RunPattern(), "^(") || !strings.HasSuffix(s.RunPattern(), ")$") {
			t.Errorf("shard %s: pattern %q is not anchored", s.Name, s.RunPattern())
		}
	}
	if _, err := ShardByName("no-such-shard"); err == nil {
		t.Error("an unknown shard was found")
	}
}

func TestReadTimings(t *testing.T) {
	log := `=== RUN   TestA
--- PASS: TestA (120.50s)
    --- PASS: TestA/x (100.00s)
        a_e2e_test.go:10: lease: waited 1m30s for [revert-rocky]
        a_e2e_test.go:11: lease: waited 20s for [revert-fresh]
--- FAIL: TestB (5.00s)
    b_e2e_test.go:3: something else
`
	got, err := ReadTimings(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	if a := got["TestA"]; a.Total != 120500*time.Millisecond || a.Wait != 90*time.Second || a.Work() != 30500*time.Millisecond {
		t.Errorf("TestA: %+v, work %s", a, a.Work())
	}
	if b := got["TestB"]; b.Wait != 0 || b.Work() != 5*time.Second {
		t.Errorf("TestB: %+v", b)
	}
}

func TestRestrictToTheSelection(t *testing.T) {
	// A change that reaches one test names only the shard that has it.
	var named []string
	for _, s := range Shards {
		if len(s.Restrict([]string{"TestRevertTerminal"})) > 0 {
			named = append(named, s.Name)
		}
	}
	if len(named) != 1 || named[0] != "revert-debian" {
		t.Errorf("TestRevertTerminal is in %v, want only revert-debian", named)
	}
	// A test that goes over every host is in each iterating shard.
	count := 0
	for _, s := range Shards {
		if len(s.Restrict([]string{"TestFirstDiscover"})) > 0 {
			count++
		}
	}
	if count != 3 {
		t.Errorf("TestFirstDiscover is in %d shards, want the 3 iterating ones", count)
	}
	if p := patternOf(nil); p != "" {
		t.Errorf("an empty selection gave the pattern %q", p)
	}
}

// TestShardCommandsNeedNoGit: what a shard starts and runs is known
// without looking at the changes, so listing them works where there is no
// git (in the container that runs the tests).
func TestShardCommandsNeedNoGit(t *testing.T) {
	var out strings.Builder
	if err := run([]string{"-shards", "-o", "json"}, &out, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	for _, s := range Shards {
		if !strings.Contains(out.String(), `"`+s.Name+`"`) {
			t.Errorf("-shards does not name %s: %s", s.Name, out.String())
		}
	}
	out.Reset()
	if err := run([]string{"-shard", "revert-lockout", "-o", "hosts"}, &out, strings.NewReader("")); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "revert-lockout revert-at revert-image" {
		t.Errorf("hosts of revert-lockout: %q", got)
	}
	if err := run([]string{"-shard", "no-such-shard"}, &out, strings.NewReader("")); err == nil {
		t.Error("an unknown shard was accepted")
	}
}

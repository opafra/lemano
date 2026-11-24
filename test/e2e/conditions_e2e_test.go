// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// The types below are what "state list -o json" prints, written out with
// the field names as literals (see output_e2e_test.go).
type objectsOutput struct {
	Target     string       `json:"target"`
	Generation int64        `json:"generation"`
	Items      []objectItem `json:"items"`
}

type objectItem struct {
	Kind     string   `json:"kind"`
	ID       string   `json:"id"`
	Notes    []string `json:"notes"`
	Problems []string `json:"problems"`
	// Status holds the object's fields; its conditions are read out of
	// status.conditions into Conditions.
	Status     map[string]any    `json:"status"`
	Conditions []objectCondition `json:"-"`
}

// UnmarshalJSON reads the conditions from the item's status.
func (it *objectItem) UnmarshalJSON(b []byte) error {
	type plain objectItem
	var p struct {
		plain
		Status struct {
			Conditions []objectCondition `json:"conditions"`
		} `json:"status"`
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	var fields struct {
		Status map[string]any `json:"status"`
	}
	if err := json.Unmarshal(b, &fields); err != nil {
		return err
	}
	delete(fields.Status, "conditions")
	*it = objectItem(p.plain)
	it.Status, it.Conditions = fields.Status, p.Status.Conditions
	return nil
}

type objectCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func (it objectItem) has(condition string) bool {
	return slices.ContainsFunc(it.Conditions, func(c objectCondition) bool { return c.Type == condition && c.Status == "True" })
}

// declaredConditions are the conditions the built-in kinds declare.
var declaredConditions = map[string][]string{
	"Package":          {"Held"},
	"File":             {"ModifiedConffile", "PendingConffileMerge", "OversizeContent"},
	"Service":          {"Failed", "Inactive", "NeedsDaemonReload"},
	"User":             {"Locked", "NoPassword"},
	"SshAuthorizedKey": {"WeakKey"},
	"SudoRule":         {"PermitsAll"},
	"FirewallRule":     {"NoDefaultDropPolicy"},
	"Sysctl":           {"LiveDiffersFromPersisted", "SetElsewhere"},
	"Mount":            {"NotMounted"},
}

// TestObjectConditionsOnRealHosts reads the objects of every lab host after
// its first discovery and checks the conditions the kinds declare against
// real data: only declared conditions show, none could not be judged, no
// note failed. It changes nothing on the hosts.
func TestObjectConditionsOnRealHosts(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		e := firstPass(t, h).env(t)
		list := decode[objectsOutput](t, e.expect(0, "state", "list", h.name, "--all", "-o", "json"))
		if list.Generation != 0 || len(list.Items) == 0 {
			t.Fatalf("state list: generation %d with %d objects, want generation 0 and some objects", list.Generation, len(list.Items))
		}
		flagged := 0
		for _, it := range list.Items {
			if it.Status == nil {
				t.Errorf("%s/%s: -o json shows no status", it.Kind, it.ID)
			}
			for _, c := range it.Conditions {
				if c.Status != "True" {
					t.Errorf("%s/%s: condition %s could not be judged: %s: %s", it.Kind, it.ID, c.Type, c.Reason, c.Message)
				}
				if !slices.Contains(declaredConditions[it.Kind], c.Type) {
					t.Errorf("%s/%s: undeclared condition %s", it.Kind, it.ID, c.Type)
				}
			}
			for _, p := range it.Problems {
				t.Errorf("%s/%s: %s", it.Kind, it.ID, p)
			}
			if len(it.Conditions) > 0 || len(it.Notes) > 0 {
				flagged++
				t.Logf("%s %s/%s: %v %q", h.name, it.Kind, it.ID, it.Conditions, it.Notes)
			}
		}

		// The same list, as the table and with only the flagged objects.
		only := decode[objectsOutput](t, e.expect(0, "state", "list", h.name, "--flagged", "-o", "json"))
		if len(only.Items) != flagged {
			t.Errorf("--flagged lists %d objects, the full list has %d flagged", len(only.Items), flagged)
		}
		table := e.expect(0, "state", "list", h.name, "--flagged").Stdout
		if flagged > 0 && !strings.HasPrefix(table, "KIND") {
			t.Errorf("the table of flagged objects:\n%s", table)
		}
		// One target: the summary below the table counts the same objects.
		target := e.expect(0, "target", "show", h.name).Stdout
		if flagged > 0 && !strings.Contains(target, "object conditions") && !onlyNotes(only.Items) {
			t.Errorf("target show lacks the object conditions:\n%s", target)
		}
		// A kind the host does not have, and a generation it does not have.
		e.expect(2, "state", "list", h.name, "--kind", "Nothing")
		e.expect(1, "state", "list", h.name, "--generation", "9")
		if all := e.expect(0, "state", "list", h.name, "--kind", "Sysctl", "--all", "-o", "json"); len(decode[objectsOutput](t, all).Items) == 0 && coverageHas(t, e, h, "Sysctl") {
			t.Errorf("no Sysctl object in the list")
		}
	})
}

// onlyNotes is true when no flagged object has a condition: the summary of
// a target counts conditions, not notes.
func onlyNotes(items []objectItem) bool {
	return !slices.ContainsFunc(items, func(it objectItem) bool { return len(it.Conditions) > 0 })
}

// coverageHas reports whether the latest generation of the host read a
// kind that has objects.
func coverageHas(t *testing.T, e *env, h labHost, kind string) bool {
	t.Helper()
	tg := decode[struct {
		Status struct {
			Coverage coverage `json:"coverage"`
		} `json:"status"`
	}](t, e.expect(0, "target", "show", h.name, "-o", "json"))
	return tg.Status.Coverage.Objects[kind] > 0
}

// TestSysctlConditions checks that a kernel parameter that
// the configuration sets to a value other than the live one
// shows LiveDiffersFromPersisted; two files that disagree show
// SetElsewhere with its note; once the live value follows, the first
// goes away. Conditions are computed when shown: the passes write
// only the generations the host's own change makes. The test changes
// a host, so it runs on its own, and it puts the host back.
func TestSysctlConditions(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := pickHost(t, true, "debian-13")
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	const key = "net.ipv4.tcp_keepalive_time"
	original := strings.TrimSpace(r.must(t, "sysctl -n "+key, true))
	persisted, other := "7300", "7400"
	if original == persisted || original == other {
		persisted, other = "7500", "7600"
	}
	const fileA, fileB = "/etc/sysctl.d/98-lemano-e2e.conf", "/etc/sysctl.d/99-lemano-e2e.conf"
	r.restore(t, "rm -f "+fileA+" "+fileB+"\nsysctl -q -w "+key+"="+original)

	b := firstPass(t, h)
	e := b.env(t)
	find := func(args ...string) (objectItem, bool) {
		t.Helper()
		list := decode[objectsOutput](t, e.expect(0, append([]string{"state", "list", h.name, "--kind", "Sysctl", "--all", "-o", "json"}, args...)...))
		for _, it := range list.Items {
			if it.ID == key {
				return it, true
			}
		}
		return objectItem{}, false
	}
	if it, ok := find(); !ok || len(it.Conditions) != 0 {
		t.Fatalf("before the change: %+v, %v; want %s without a condition", it, ok, key)
	}

	// Persisted, not live: a reboot would change it.
	r.must(t, "printf '"+key+" = "+persisted+"\\n' > "+fileA, true)
	if res := e.discover(0, h.name); res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("after the file: result = %+v, want generation 1", res)
	}
	it, _ := find()
	if !it.has("LiveDiffersFromPersisted") || it.has("SetElsewhere") {
		t.Errorf("persisted %s, live %s: conditions = %+v, want LiveDiffersFromPersisted only", persisted, original, it.Conditions)
	}
	if human := e.expect(0, "state", "list", h.name, "--kind", "Sysctl", "--flagged").Stdout; !strings.Contains(human, "LiveDiffersFromPersisted") {
		t.Errorf("the table lacks the condition:\n%s", human)
	}
	if target := e.expect(0, "target", "show", h.name).Stdout; !strings.Contains(target, "Sysctl LiveDiffersFromPersisted") {
		t.Errorf("target show lacks the count:\n%s", target)
	}

	// Two files that disagree: the later one applies, the note names the
	// earlier one.
	r.must(t, "printf '"+key+" = "+other+"\\n' > "+fileB, true)
	if res := e.discover(0, h.name); res.Generation == nil || *res.Generation != 2 {
		t.Fatalf("after the second file: result = %+v, want generation 2", res)
	}
	it, _ = find()
	if !it.has("LiveDiffersFromPersisted") || !it.has("SetElsewhere") {
		t.Errorf("two files: conditions = %+v, want both conditions", it.Conditions)
	}
	if len(it.Notes) != 1 || !strings.Contains(it.Notes[0], "2 files") || !strings.Contains(it.Notes[0], fileB+" applies") {
		t.Errorf("two files: notes = %q, want one that counts the files and names %s", it.Notes, fileB)
	}

	// The live value follows the configuration: LiveDiffersFromPersisted
	// goes, SetElsewhere stays while the files disagree.
	r.must(t, "sysctl -q -w "+key+"="+other, true)
	e.discover(0, h.name)
	it, _ = find()
	if it.has("LiveDiffersFromPersisted") || !it.has("SetElsewhere") {
		t.Errorf("live %s: conditions = %+v, want SetElsewhere only", other, it.Conditions)
	}

	// An older generation shows what it showed then.
	old, _ := find("--generation", "1")
	if !old.has("LiveDiffersFromPersisted") {
		t.Errorf("generation 1: conditions = %+v, want LiveDiffersFromPersisted", old.Conditions)
	}
	e.expect(0, "verify", h.name)
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/opafra/lemano/internal/cond"
)

func evalEnv(t *testing.T) *cond.Env {
	t.Helper()
	env, err := cond.New(testSeal)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// liveCondition matches the declaration of the first Sysctl condition.
var liveCondition = regexp.MustCompile(`(?s)(- name: LiveDiffersFromPersisted\n    when: )>-\n.*?\n(  # Several)`)

// setLive replaces the expression of LiveDiffersFromPersisted.
func setLive(m fstest.MapFS, expr string) {
	text := string(m["sysctl/kind.yaml"].Data)
	out := liveCondition.ReplaceAllString(text, "${1}'"+expr+"'\n${2}")
	if out == text {
		panic("setLive: the declaration of LiveDiffersFromPersisted was not found")
	}
	m["sysctl/kind.yaml"] = &fstest.MapFile{Data: []byte(out)}
}

func TestLoadRefusesBadExpressions(t *testing.T) {
	tests := []struct {
		name string
		edit func(m fstest.MapFS)
		want string
	}{
		{"does not compile", func(m fstest.MapFS) { setLive(m, "status.live ==") }, "condition LiveDiffersFromPersisted"},
		{"undeclared variable", func(m fstest.MapFS) { setLive(m, `host.live == "x"`) }, "undeclared reference"},
		{"not a bool", func(m fstest.MapFS) { setLive(m, `status.live + "x"`) }, "not a bool"},
		{"unknown function", func(m fstest.MapFS) { setLive(m, `exec("id") == ""`) }, "undeclared reference"},
		{"field not in the schema", func(m fstest.MapFS) { setLive(m, "has(status.livee)") }, "status.livee is not a status field"},
		{"volatile field", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "volatile: []", "volatile: [source]")
			setLive(m, "has(status.source)")
		}, "status.source is volatile"},
		{"condition declared twice", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "  - name: SetElsewhere", "  - name: LiveDiffersFromPersisted")
		}, "declared twice"},
		{"bad condition name", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "name: SetElsewhere", "name: set_elsewhere")
		}, "does not match the contract"},
		{"unknown key in a condition", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "  - name: SetElsewhere", "  - colour: red\n    name: SetElsewhere")
		}, "does not match the contract"},
		{"note placeholder does not compile", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "{status.source}", "{status.}")
		}, "note 1 placeholder"},
		{"note placeholder names a missing field", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "{status.source}", "{status.nothing}")
		}, "status.nothing is not a status field"},
		{"note placeholder is a list", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "{status.source}", "{[1, 2]}")
		}, "cannot be written"},
		{"note text with a lone brace", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "different values; {status", "different values; } {status")
		}, "note 1: text"},
		{"conditions is not a list", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "conditions:", "conditions: {}\nunused:")
		}, "does not match the contract"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(kindFS(t, tt.edit))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func names(r Evaluation) []string {
	var out []string
	for _, c := range r.Conditions {
		out = append(out, c.Name)
	}
	return out
}

func TestEvaluateBuiltinKinds(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	env := evalEnv(t)
	type m = map[string]any
	type l = []any
	tests := []struct {
		kind   string
		name   string
		status m
		want   []string
		notes  []string
	}{
		{"Sysctl", "live differs", m{"live": "1", "persisted": "0", "source": "/etc/a", "sources": l{m{"file": "/etc/a", "value": "0"}}}, []string{"LiveDiffersFromPersisted"}, nil},
		{"Sysctl", "live equals", m{"live": "1", "persisted": "1", "source": "/etc/a", "sources": l{m{"file": "/etc/a", "value": "1"}}}, nil, nil},
		{"Sysctl", "not persisted", m{"live": "1"}, nil, nil},
		{"Sysctl", "not live", m{"persisted": "1", "source": "/etc/a", "sources": l{m{"file": "/etc/a", "value": "1"}}}, nil, nil},
		{"Sysctl", "set elsewhere", m{"live": "0", "persisted": "0", "source": "/etc/b", "sources": l{m{"file": "/etc/a", "value": "1"}, m{"file": "/etc/b", "value": "0"}}},
			[]string{"SetElsewhere"}, []string{"set in 2 files with different values; /etc/b applies"}},
		{"Sysctl", "same words, other white space", m{"live": "4\t4\t1\t7", "persisted": "4 4  1 7", "source": "/etc/b", "sources": l{m{"file": "/etc/a", "value": "4 4 1 7"}, m{"file": "/etc/b", "value": "4 4  1 7"}}}, nil, nil},
		{"Sysctl", "two files agree", m{"live": "0", "persisted": "0", "source": "/etc/b", "sources": l{m{"file": "/etc/a", "value": "0"}, m{"file": "/etc/b", "value": "0"}}}, nil, nil},
		{"Package", "held", m{"version": "1", "held": true}, []string{"Held"}, nil},
		{"Package", "not held", m{"version": "1", "held": false}, nil, nil},
		{"Package", "no held field", m{"version": "1"}, nil, nil},
		{"File", "modified conffile", m{"type": "file", "ownership": "package", "packageOwner": "openssh-server", "packageModified": true},
			[]string{"ModifiedConffile"}, []string{"differs from the copy in the package openssh-server"}},
		{"File", "package directory differs", m{"type": "dir", "ownership": "package", "packageOwner": "apt", "packageModified": true}, nil, nil},
		{"File", "package file intact", m{"type": "file", "ownership": "package", "packageOwner": "x", "packageModified": false}, nil, nil},
		{"File", "parked copy", m{"type": "file", "parkedCopies": l{"/etc/x.dpkg-dist"}}, []string{"PendingConffileMerge"}, nil},
		{"File", "oversize", m{"type": "file", "oversize": true}, []string{"OversizeContent"}, nil},
		{"Service", "failed", m{"activeState": "failed", "unitFileState": "enabled"}, []string{"Failed"}, nil},
		{"Service", "enabled but inactive", m{"activeState": "inactive", "unitFileState": "enabled", "type": "simple"}, []string{"Inactive"}, nil},
		{"Service", "inactive behind a socket", m{"activeState": "inactive", "unitFileState": "enabled", "triggeredBy": l{"ssh.socket"}}, nil, nil},
		{"Service", "inactive one-shot", m{"activeState": "inactive", "unitFileState": "enabled", "type": "oneshot"}, nil, nil},
		{"Service", "disabled", m{"activeState": "inactive", "unitFileState": "disabled"}, nil, nil},
		{"Service", "needs reload", m{"activeState": "active", "needsDaemonReload": true}, []string{"NeedsDaemonReload"}, nil},
		{"User", "locked ordinary account", m{"uid": int64(1000), "system": false, "locked": true, "hasPassword": false, "emptyPassword": false}, []string{"Locked"}, nil},
		{"User", "locked root", m{"uid": int64(0), "system": true, "locked": true, "hasPassword": false, "emptyPassword": false}, []string{"Locked"}, nil},
		{"User", "locked service account", m{"uid": int64(104), "system": true, "locked": true, "hasPassword": false, "emptyPassword": false}, nil, nil},
		{"User", "empty password", m{"uid": int64(1000), "system": false, "locked": false, "hasPassword": false, "emptyPassword": true}, []string{"NoPassword"}, nil},
		{"User", "password unreadable", m{"uid": int64(1000), "system": false}, nil, nil},
		{"SshAuthorizedKey", "small RSA", m{"type": "ssh-rsa", "bits": int64(2048), "file": "/f"}, []string{"WeakKey"}, []string{"an RSA key of 2048 bits; 3072 bits or more is recommended"}},
		{"SshAuthorizedKey", "RSA 3072", m{"type": "ssh-rsa", "bits": int64(3072), "file": "/f"}, nil, nil},
		{"SshAuthorizedKey", "DSA", m{"type": "ssh-dss", "bits": int64(1024), "file": "/f"}, []string{"WeakKey"}, nil},
		{"SshAuthorizedKey", "ed25519", m{"type": "ssh-ed25519", "bits": int64(256), "file": "/f"}, nil, nil},
		{"SudoRule", "ALL without password", m{"entries": int64(1), "rules": l{m{"users": l{"%admin"}, "hosts": l{"ALL"}, "nopasswd": true, "commands": l{testSeal([]byte("ALL"))}}}}, []string{"PermitsAll"}, nil},
		{"SudoRule", "ALL with password", m{"entries": int64(1), "rules": l{m{"users": l{"%admin"}, "hosts": l{"ALL"}, "nopasswd": false, "commands": l{testSeal([]byte("ALL"))}}}}, nil, nil},
		{"SudoRule", "one command without password", m{"entries": int64(1), "rules": l{m{"users": l{"bob"}, "hosts": l{"ALL"}, "nopasswd": true, "commands": l{testSeal([]byte("/bin/ls"))}}}}, nil, nil},
		{"SudoRule", "no rules", m{"entries": int64(0)}, nil, nil},
		{"FirewallRule", "nft input accept", m{"backend": "nftables", "entry": "policy", "policy": "accept", "hook": "input", "chainType": "filter"}, []string{"NoDefaultDropPolicy"}, nil},
		{"FirewallRule", "firewalld input accept", m{"backend": "nftables", "entry": "policy", "policy": "accept", "hook": "input", "chainType": "filter", "family": "inet", "table": "firewalld", "chain": "filter_INPUT"}, nil, nil},
		{"FirewallRule", "nft input drop", m{"backend": "nftables", "entry": "policy", "policy": "drop", "hook": "input", "chainType": "filter"}, nil, nil},
		{"FirewallRule", "nft forward accept", m{"backend": "nftables", "entry": "policy", "policy": "accept", "hook": "forward", "chainType": "filter"}, nil, nil},
		{"FirewallRule", "nft nat input accept", m{"backend": "nftables", "entry": "policy", "policy": "accept", "hook": "input", "chainType": "nat"}, nil, nil},
		{"FirewallRule", "ufw incoming accept", m{"backend": "ufw", "entry": "policy", "policy": "accept", "chain": "incoming"}, []string{"NoDefaultDropPolicy"}, nil},
		{"FirewallRule", "a rule", m{"backend": "nftables", "entry": "rule", "action": "accept"}, nil, nil},
		{"Mount", "in fstab, not mounted", m{"mounted": false, "inFstab": true}, []string{"NotMounted"}, nil},
		{"Mount", "mounted", m{"mounted": true, "inFstab": true}, nil, nil},
		{"Mount", "mounted, not in fstab", m{"mounted": true, "inFstab": false}, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.kind+" "+tt.name, func(t *testing.T) {
			k, ok := set.Get(tt.kind)
			if !ok {
				t.Fatalf("no kind %s", tt.kind)
			}
			got := k.Evaluate(context.Background(), env, tt.status)
			if !slices.Equal(names(got), tt.want) {
				t.Errorf("conditions = %v, want %v (%+v)", names(got), tt.want, got)
			}
			for _, c := range got.Conditions {
				if c.Status != ConditionTrue {
					t.Errorf("condition %s is %s: %s", c.Name, c.Status, c.Message)
				}
			}
			if !slices.Equal(got.Notes, tt.notes) {
				t.Errorf("notes = %q, want %q", got.Notes, tt.notes)
			}
			if len(got.Problems) > 0 {
				t.Errorf("problems: %v", got.Problems)
			}
		})
	}
}

// A condition that cannot be judged on a status is unknown, not absent.
func TestEvaluateUnknown(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("SshAuthorizedKey")
	// Not valid for the kind's schema (no type), so the expression fails.
	got := k.Evaluate(context.Background(), evalEnv(t), map[string]any{"file": "/f"})
	if len(got.Conditions) != 1 || got.Conditions[0].Status != ConditionUnknown ||
		got.Conditions[0].Reason != ReasonEvaluationError || !strings.Contains(got.Conditions[0].Message, "no such key") {
		t.Errorf("conditions = %+v", got.Conditions)
	}
	if len(got.Problems) != 1 {
		t.Errorf("problems = %v, want the note's failure", got.Problems)
	}
}

// Conditions are computed on the status given: Evaluate keeps nothing and
// changes nothing, so a changed expression never rewrites a record.
func TestEvaluateDoesNotChangeStatus(t *testing.T) {
	set, _ := Builtin()
	k, _ := set.Get("Sysctl")
	status := map[string]any{"live": "1", "persisted": "0"}
	k.Evaluate(context.Background(), evalEnv(t), status)
	if len(status) != 2 || status["live"] != "1" || status["persisted"] != "0" {
		t.Errorf("status = %v", status)
	}
}

func TestEvaluateCostLimit(t *testing.T) {
	m := kindFS(t, nil)
	setLive(m, `status.sources.exists(a, status.sources.exists(b, a.value + b.value == "x"))`)
	set, err := Load(m)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("Sysctl")
	sources := make([]any, 3000)
	for i := range sources {
		sources[i] = map[string]any{"file": "/f", "value": "v"}
	}
	got := k.Evaluate(context.Background(), evalEnv(t), map[string]any{"sources": sources})
	if len(got.Conditions) == 0 || got.Conditions[0].Name != "LiveDiffersFromPersisted" ||
		got.Conditions[0].Status != ConditionUnknown || got.Conditions[0].Reason != ReasonCostLimit {
		t.Errorf("conditions = %+v, want LiveDiffersFromPersisted unknown by cost", got.Conditions)
	}
}

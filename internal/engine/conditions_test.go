// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
	builtin "github.com/opafra/lemano/kinds"
)

// conditionKinds is Sysctl with the built-in SudoRule and SshAuthorizedKey,
// whose conditions need a status the tests can build.
func conditionKinds(t *testing.T, edit func(name, text string) string) *kinds.Set {
	t.Helper()
	m := fstest.MapFS{}
	for _, dir := range []string{"sysctl", "sudorule", "sshauthorizedkey"} {
		for _, f := range []string{"kind.yaml", "schema.json", "read.sh"} {
			b, err := fs.ReadFile(builtin.FS, dir+"/"+f)
			if err != nil {
				t.Fatal(err)
			}
			text := string(b)
			if edit != nil {
				text = edit(dir+"/"+f, text)
			}
			m[dir+"/"+f] = &fstest.MapFile{Data: []byte(text)}
		}
	}
	b, err := fs.ReadFile(builtin.FS, "helpers.sh")
	if err != nil {
		t.Fatal(err)
	}
	m["helpers.sh"] = &fstest.MapFile{Data: b}
	set, err := kinds.Load(m)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func conditionStream() fake.Response {
	return fake.Response{Stdout: testutil.Stream{Facts: testutil.DebianFacts("web-07"), Objects: []testutil.Object{
		// Live 1, persisted 0: a reboot would change it.
		{Kind: "Sysctl", ID: "net.ipv4.ip_forward", Fields: [][2]string{
			{"live", "1"}, {"persisted", "0"}, {"source", "/etc/sysctl.d/10-a.conf"},
			{"sources.0.file", "/etc/sysctl.d/10-a.conf"}, {"sources.0.value", "0"},
		}},
		{Kind: "Sysctl", ID: "vm.swappiness", Fields: [][2]string{{"live", "60"}}},
		{Kind: "SudoRule", ID: "/etc/sudoers.d/admin", Fields: [][2]string{
			{"entries", "1"},
			{"rules.0.users.0", "%admin"}, {"rules.0.hosts.0", "ALL"}, {"rules.0.nopasswd", "true"},
			{"rules.0.tags.0", "NOPASSWD"}, {"rules.0.commands.0", "ALL"},
		}},
		{Kind: "SudoRule", ID: "/etc/sudoers.d/backup", Fields: [][2]string{
			{"entries", "1"},
			{"rules.0.users.0", "backup"}, {"rules.0.hosts.0", "ALL"}, {"rules.0.nopasswd", "true"},
			{"rules.0.tags.0", "NOPASSWD"}, {"rules.0.commands.0", "/usr/local/bin/backup"},
		}},
		{Kind: "SshAuthorizedKey", ID: "backup/SHA256:b8akR/k8lq3n/HRAtsEc2pEfq8LADhwCoWd5RUZ/BKE", Fields: [][2]string{
			{"type", "ssh-rsa"}, {"bits", "2048"}, {"file", "/home/backup/.ssh/authorized_keys"},
		}},
	}}.Bytes()}
}

func conditionTypes(it v1alpha1.ObjectItem) []string {
	var out []string
	for _, c := range it.Conditions {
		out = append(out, c.Type)
	}
	return out
}

func objectItem(t *testing.T, list *v1alpha1.ObjectList, kind, id string) v1alpha1.ObjectItem {
	t.Helper()
	for _, it := range list.Items {
		if it.Kind == kind && it.ID == id {
			return it
		}
	}
	t.Fatalf("no %s/%s in the list", kind, id)
	return v1alpha1.ObjectItem{}
}

func TestObjectConditions(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = conditionKinds(t, nil)
	h.host("web-07", conditionStream(), conditionStream())
	tg := target("web-07", nil)
	if r := h.discoverFull(t, tg); r.Generation == nil || *r.Generation != 0 {
		t.Fatalf("first pass = %+v", r)
	}

	list, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	if list.Generation != 0 || len(list.Items) != 5 {
		t.Fatalf("list = generation %d, %d items; want generation 0, 5 items", list.Generation, len(list.Items))
	}
	tests := []struct {
		kind, id string
		want     []string
	}{
		{"Sysctl", "net.ipv4.ip_forward", []string{"LiveDiffersFromPersisted"}},
		{"Sysctl", "vm.swappiness", nil},
		// "ALL" is stored as a keyed hash: the condition finds it by the
		// stored form of the same text.
		{"SudoRule", "/etc/sudoers.d/admin", []string{"PermitsAll"}},
		{"SudoRule", "/etc/sudoers.d/backup", nil},
		{"SshAuthorizedKey", "backup/SHA256:b8akR/k8lq3n/HRAtsEc2pEfq8LADhwCoWd5RUZ/BKE", []string{"WeakKey"}},
	}
	for _, tt := range tests {
		it := objectItem(t, list, tt.kind, tt.id)
		if got := conditionTypes(it); !slices.Equal(got, tt.want) {
			t.Errorf("%s/%s conditions = %v, want %v", tt.kind, tt.id, got, tt.want)
		}
		for _, c := range it.Conditions {
			if c.Status != v1alpha1.ConditionTrue {
				t.Errorf("%s/%s: condition %s is %s: %s", tt.kind, tt.id, c.Type, c.Status, c.Message)
			}
		}
		if it.Status != nil {
			t.Errorf("%s/%s carries its status without being asked", tt.kind, tt.id)
		}
	}
	if n := objectItem(t, list, "SshAuthorizedKey", "backup/SHA256:b8akR/k8lq3n/HRAtsEc2pEfq8LADhwCoWd5RUZ/BKE").Notes; len(n) != 1 || !strings.Contains(n[0], "2048 bits") {
		t.Errorf("SshAuthorizedKey notes = %q", n)
	}

	// The filters.
	flagged, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Flagged: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(flagged.Items) != 3 {
		t.Errorf("flagged = %d items, want 3", len(flagged.Items))
	}
	one, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Kind: "Sysctl"})
	if err != nil || len(one.Items) != 2 {
		t.Errorf("kind filter: %v, %d items; want 2", err, len(one.Items))
	}
	if _, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Kind: "Nothing"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an unknown kind: error = %v, want ErrInvalid", err)
	}
	if _, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Generation: new(int64(9))}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an unknown generation: error = %v", err)
	}
	if _, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "nobody"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown target: error = %v, want ErrNotFound", err)
	}

	// With the status: sensitive commands are keyed hashes, never text.
	full, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Kind: "SudoRule", IncludeStatus: true})
	if err != nil {
		t.Fatal(err)
	}
	admin := objectItem(t, full, "SudoRule", "/etc/sudoers.d/admin")
	rules, _ := admin.Status["rules"].([]any)
	if len(rules) != 1 {
		t.Fatalf("status = %v", admin.Status)
	}
	cmds, _ := rules[0].(map[string]any)["commands"].([]any)
	if len(cmds) != 1 || !strings.HasPrefix(cmds[0].(string), "hmac-sha256:") {
		t.Errorf("the commands of a SudoRule are %v, want a keyed hash", cmds)
	}
	if b, _ := json.Marshal(full); strings.Contains(string(b), `"commands":["ALL"]`) {
		t.Errorf("the status of a SudoRule shows its commands as written: %s", b)
	}

	// The summary of one target.
	got, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	want := []v1alpha1.ObjectConditionCount{
		{Kind: "SshAuthorizedKey", Type: "WeakKey", Status: "True", Count: 1},
		{Kind: "SudoRule", Type: "PermitsAll", Status: "True", Count: 1},
		{Kind: "Sysctl", Type: "LiveDiffersFromPersisted", Status: "True", Count: 1},
	}
	if diff := cmp.Diff(want, got.Status.ObjectConditions); diff != "" {
		t.Errorf("object conditions (-want +got):\n%s", diff)
	}
	// A list of targets does not read every object.
	all, err := h.eng.GetTargets(t.Context(), targets.Selector{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Items) != 1 || all.Items[0].Status.ObjectConditions != nil {
		t.Errorf("a list of targets carries object conditions: %+v", all.Items)
	}

	// Conditions are never stored: a record has none, and a second pass of
	// the same host writes no generation.
	rec := h.record(t, 0, "Sysctl/net.ipv4.ip_forward")
	for name := range rec {
		if strings.Contains(strings.ToLower(name), "condition") || strings.Contains(strings.ToLower(name), "note") {
			t.Errorf("the record holds %q: %v", name, rec)
		}
	}
	if second := h.discoverFull(t, tg); second.Generation != nil {
		t.Errorf("the same host wrote generation %d", *second.Generation)
	}
}

// A condition is computed when shown: changing its expression changes what
// the same generation says, and writes nothing.
func TestConditionsFollowTheDeclaration(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = conditionKinds(t, nil)
	h.host("web-07", conditionStream())
	if r := h.discoverFull(t, target("web-07", nil)); r.Generation == nil {
		t.Fatalf("first pass = %+v", r)
	}
	before, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}

	// The same kinds, with the Sysctl condition turned round.
	h.eng.kinds = conditionKinds(t, func(name, text string) string {
		if name == "sysctl/kind.yaml" {
			return strings.Replace(text, "words(status.live) != words(status.persisted)", "words(status.live) == words(status.persisted)", 1)
		}
		return text
	})
	list, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Kind: "Sysctl"})
	if err != nil {
		t.Fatal(err)
	}
	if got := conditionTypes(objectItem(t, list, "Sysctl", "net.ipv4.ip_forward")); len(got) != 0 {
		t.Errorf("with the new expression conditions = %v, want none", got)
	}
	after, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(before.Generations, after.Generations); diff != "" {
		t.Errorf("history changed with the expression (-before +after):\n%s", diff)
	}
}

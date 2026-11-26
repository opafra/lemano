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

func declaredSudoers(t *testing.T, objects ...testutil.Object) *v1alpha1.Declaration {
	t.Helper()
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(objects...))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func sudoersFile(id string, fields ...[2]string) testutil.Object {
	return testutil.Object{Kind: "SudoRule", ID: id, Fields: fields}
}

// A file of several rules is declared as its content: Defaults lines,
// aliases, rules and includes, each in the order of the file, with the
// commands written unless they look like a secret.
func TestDeclarationWritesASudoersFile(t *testing.T) {
	d := declaredSudoers(t, sudoersFile("/etc/sudoers.d/ops",
		[2]string{"entries", "9"},
		[2]string{"defaults.0", "Defaults env_reset"}, [2]string{"defaults.1", "Defaults:ADMINS !requiretty"},
		[2]string{"defaults.2", `Defaults mailerflags="-t --password hunter2value"`},
		[2]string{"aliases.0.type", "User_Alias"}, [2]string{"aliases.0.name", "ADMINS"},
		[2]string{"aliases.0.members.0", "alice"}, [2]string{"aliases.0.members.1", "bob"},
		[2]string{"aliases.1.type", "Cmnd_Alias"}, [2]string{"aliases.1.name", "SERVICES"},
		[2]string{"aliases.1.commands.0", "/usr/bin/systemctl restart nginx"},
		[2]string{"aliases.1.commands.1", "/usr/local/bin/push --token=hunter2value"},
		[2]string{"rules.0.users.0", "ADMINS"}, [2]string{"rules.0.hosts.0", "ALL"},
		[2]string{"rules.0.runAs", "ALL:ALL"}, [2]string{"rules.0.tags.0", "NOPASSWD"}, [2]string{"rules.0.tags.1", "SETENV"},
		[2]string{"rules.0.nopasswd", "true"}, [2]string{"rules.0.commands.0", "SERVICES"},
		[2]string{"rules.1.users.0", "%deploy"}, [2]string{"rules.1.hosts.0", "web1"}, [2]string{"rules.1.nopasswd", "false"},
		[2]string{"rules.1.commands.0", "!/bin/su"}, [2]string{"rules.1.commands.1", "/usr/bin/rsync --password=hunter2value /srv"},
		[2]string{"includes.0", "@includedir /etc/sudoers.d.local"}))
	got := resourceOf(t, d, "SudoRule", "/etc/sudoers.d/ops")
	want := map[string]any{
		"defaults": []any{"Defaults env_reset", "Defaults:ADMINS !requiretty"},
		"aliases": []any{
			map[string]any{"type": "User_Alias", "name": "ADMINS", "members": []any{"alice", "bob"}},
			map[string]any{"type": "Cmnd_Alias", "name": "SERVICES", "commands": []any{"/usr/bin/systemctl restart nginx"}},
		},
		"rules": []any{
			map[string]any{"users": []any{"ADMINS"}, "runAs": "ALL:ALL", "tags": []any{"NOPASSWD", "SETENV"}, "commands": []any{"SERVICES"}},
			map[string]any{"users": []any{"%deploy"}, "hosts": []any{"web1"}, "commands": []any{"!/bin/su"}},
		},
		"includes": []any{"@includedir /etc/sudoers.d.local"},
	}
	if diff := cmp.Diff(want, got.Spec); diff != "" {
		t.Errorf("spec (-want +got):\n%s", diff)
	}
	notes := strings.Join(got.Comments, "\n")
	for _, w := range []string{
		"alias SERVICES: 1 command left out: its text was not kept (too long, looks like a secret, or read before texts were kept)",
		"rule 2: 1 command left out: its text was not kept (too long, looks like a secret, or read before texts were kept)",
		"Defaults line 3 left out: it looks like it holds a secret: credential on a command line",
	} {
		if !strings.Contains(notes, w) {
			t.Errorf("comments lack %q:\n%s", w, notes)
		}
	}
	if strings.Contains(notes+strings.Join(d.Head, "\n"), "hunter2") {
		t.Errorf("the declaration names a secret: %s", notes)
	}
}

// A file with one plain rule keeps the fields of a rule, and its commands
// are written whoever can read the file; one that has a tag the fields do
// not say, or a Defaults line, is declared as its content.
func TestDeclarationSudoersFormOfOneRule(t *testing.T) {
	d := declaredSudoers(t,
		sudoRuleIn("/etc/sudoers.d/plain", "/usr/bin/systemctl restart app"),
		sudoersFile("/etc/sudoers.d/setenv", [2]string{"entries", "1"},
			[2]string{"rules.0.users.0", "alice"}, [2]string{"rules.0.hosts.0", "ALL"}, [2]string{"rules.0.nopasswd", "false"},
			[2]string{"rules.0.tags.0", "SETENV"}, [2]string{"rules.0.commands.0", "/bin/env"}),
		sudoersFile("/etc/sudoers.d/defaults", [2]string{"entries", "2"}, [2]string{"defaults.0", "Defaults !lecture"},
			[2]string{"rules.0.users.0", "alice"}, [2]string{"rules.0.hosts.0", "ALL"}, [2]string{"rules.0.nopasswd", "false"},
			[2]string{"rules.0.commands.0", "ALL"}),
		sudoersFile("/etc/sudoers.d/empty", [2]string{"entries", "0"}))
	plain := resourceOf(t, d, "SudoRule", "/etc/sudoers.d/plain").Spec
	if got, _ := plain["commands"].([]any); len(got) != 1 || got[0] != "/usr/bin/systemctl restart app" || plain["users"] == nil || plain["rules"] != nil {
		t.Errorf("plain rule = %v", plain)
	}
	setenv := resourceOf(t, d, "SudoRule", "/etc/sudoers.d/setenv").Spec
	rules, _ := setenv["rules"].([]any)
	if len(rules) != 1 || setenv["users"] != nil {
		t.Errorf("rule with a tag = %v", setenv)
	}
	if first, _ := rules[0].(map[string]any); first["tags"] == nil || first["commands"] == nil {
		t.Errorf("rule with a tag = %v", rules)
	}
	if got := resourceOf(t, d, "SudoRule", "/etc/sudoers.d/defaults").Spec; got["defaults"] == nil || got["rules"] == nil {
		t.Errorf("file with a Defaults line = %v", got)
	}
	// A file with nothing in it has nothing to declare: it is counted.
	for _, r := range resources(d) {
		if r.Name == "/etc/sudoers.d/empty" {
			t.Errorf("an empty sudoers file is declared: %v", r)
		}
	}
	if head := strings.Join(d.Head, "\n"); !strings.Contains(head, "SudoRule 1: sudoers files with no entry") {
		t.Errorf("head does not count the empty file:\n%s", head)
	}
}

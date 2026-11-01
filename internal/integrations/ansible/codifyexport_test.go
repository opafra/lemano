// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A rule added to a project that already enables ufw brings no second task
// that enables it, and the edit names the existing role as such.
func TestCodifyEnablesUfwOnce(t *testing.T) {
	rule := v1alpha1.ObjectItem{Kind: "FirewallRule", ID: "in/tcp/8080/", Status: map[string]any{"backend": "ufw", "entry": "rule", "enabled": true,
		"action": "accept", "direction": "in", "protocol": "tcp", "port": "8080", "expression": "allow tcp 8080 0.0.0.0/0 any 0.0.0.0/0 in"}}
	run := func(t *testing.T, tasks []TaskResult) (string, *CodifyPlan) {
		t.Helper()
		root := codifyProject(t)
		dir := filepath.Join(root, "roles", "firewall", "tasks")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "main.yml")
		text := "---\n- name: Enable ufw\n  community.general.ufw:\n    state: enabled\n"
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		for i := range tasks {
			tasks[i].Path = file + ":2"
		}
		h := CodifyHost{Host: "web1", Objects: &v1alpha1.ObjectList{Items: []v1alpha1.ObjectItem{rule}}, Tasks: tasks,
			Check: HostCheck{Host: "web1", Objects: []CheckedObject{{ID: "FirewallRule/in/tcp/8080/", State: StateForgotten}}}}
		plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
		if err != nil {
			t.Fatal(err)
		}
		return string(plan.Files["roles/firewall/tasks/main.yml"].New), plan
	}
	enable := TaskResult{Name: "Enable ufw", Action: "community.general.ufw", Args: map[string]string{"state": "enabled"}}
	got, plan := run(t, []TaskResult{enable})
	if !strings.Contains(got, "port") {
		t.Fatalf("the rule is not added:\n%s\n%+v", got, plan.Findings)
	}
	if n := strings.Count(got, "state: enabled"); n != 1 {
		t.Errorf("%d tasks enable ufw:\n%s", n, got)
	}
	if edits := strings.Join(plan.Findings[0].Edits, "\n"); strings.Contains(edits, "(a new role)") {
		t.Errorf("an existing role is called new:\n%s", edits)
	}
	// With no such task in the run, the rule's export brings one.
	got, _ = run(t, nil)
	if n := strings.Count(got, "state: enabled"); n != 2 {
		t.Errorf("without a task of the run, the export's task is not added (%d):\n%s", n, got)
	}
}

// Forgotten objects of the other kinds are written with the export's
// tasks, their values written into the tasks; ufw is never enabled while
// some of its rules are in no role.
func TestCodifyForgottenKinds(t *testing.T) {
	root := codifyProject(t)
	eh := fixtureHost("web1")
	h := CodifyHost{Host: "web1", Objects: eh.Objects, Contents: eh.Contents, Check: HostCheck{Host: "web1"}}
	ids := []string{"User/deploy", "Group/ops", "Sysctl/vm.swappiness", "SudoRule//etc/sudoers.d/deploy",
		"Service/nginx.service", "FirewallRule/in/tcp/22/10.0.0.0/8"}
	for _, id := range ids {
		h.Check.Objects = append(h.Check.Objects, CheckedObject{ID: id, State: StateForgotten})
	}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for p, fe := range plan.Files {
		all += "=== " + p + "\n" + string(fe.New)
	}
	for _, s := range []string{"=== roles/users/tasks/main.yml", "name: deploy", "=== roles/system/tasks/main.yml",
		"vm.swappiness", "community.general.ufw", "=== roles/nginx/tasks/main.yml", "    - app\n    - users\n"} {
		if !strings.Contains(all, s) {
			t.Errorf("edits lack %q", s)
		}
	}
	if strings.Contains(all, "state: enabled\n") && strings.Contains(all, "Enable ufw") {
		t.Error("ufw enabled while some of its rules are in no role")
	}
	if strings.Contains(all, sudoRule) || strings.Contains(all, "users_users") || strings.Contains(all, "system_sysctl_files") ||
		strings.Contains(all, "as Lemano last saw them") {
		t.Errorf("a secret in plain text, or a list variable left in the tasks:\n%s", all)
	}
	for _, f := range plan.Findings {
		if f.NotPatched != "" && f.ID != "SudoRule//etc/sudoers.d/deploy" {
			t.Errorf("%s not patched: %s", f.ID, f.NotPatched)
		}
	}
	if t.Failed() {
		t.Log(all)
	}
}

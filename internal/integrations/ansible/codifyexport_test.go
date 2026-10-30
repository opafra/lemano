// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path/filepath"
	"strings"
	"testing"
)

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

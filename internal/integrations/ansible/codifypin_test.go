// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A pinned version is updated to the one the server runs: the apt form
// in a list of names, the dnf form in a scalar, and a variable that holds
// the pinned name.
func TestCodifyPackagePins(t *testing.T) {
	cases := []struct {
		name, tasks, defaults, args, version, wantFile, want string
	}{
		{"apt form in a list", "---\n- name: Tools\n  ansible.builtin.apt:\n    name:\n      - curl\n      - nginx=1.22.1-9 # pinned\n",
			"", "curl,nginx=1.22.1-9", "1.24.0-1", "roles/app/tasks/main.yml", "      - nginx=1.24.0-1 # pinned\n"},
		{"dnf form in a scalar", "---\n- name: Web\n  ansible.builtin.dnf:\n    name: 'nginx-1.20.1-14.el9'\n",
			"", "nginx-1.20.1-14.el9", "1.24.0-1.el9", "roles/app/tasks/main.yml", "    name: 'nginx-1.24.0-1.el9'\n"},
		{"variable", "---\n- name: Web\n  ansible.builtin.apt:\n    name: \"{{ app_nginx }}\"\n",
			"---\napp_nginx: nginx=1.22.1-9\n", "nginx=1.22.1-9", "1.24.0-1", "roles/app/defaults/main.yml", "app_nginx: nginx=1.24.0-1\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"site.yml": "---\n- hosts: all\n  roles:\n    - app\n", "roles/app/tasks/main.yml": tc.tasks}
			if tc.defaults != "" {
				files["roles/app/defaults/main.yml"] = tc.defaults
			}
			root := writeProject(t, files)
			action := "ansible.builtin.apt"
			if strings.Contains(tc.tasks, "dnf") {
				action = "ansible.builtin.dnf"
			}
			task := TaskResult{Name: strings.Split(strings.Split(tc.tasks, "name: ")[1], "\n")[0], Action: action, Role: "app", Changed: true,
				Path: filepath.Join(root, "roles", "app", "tasks", "main.yml") + ":2", Args: map[string]string{"name": tc.args}}
			ref := taskRef(task, "")
			h := CodifyHost{Host: "web1", Tasks: []TaskResult{task}, Objects: &v1alpha1.ObjectList{Items: []v1alpha1.ObjectItem{
				obj("Package", "nginx", map[string]any{"version": tc.version, "manual": true}),
			}}, Check: HostCheck{Objects: []CheckedObject{{ID: "Package/nginx", State: StateDrifted, Task: &ref}}}}
			plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
			if err != nil {
				t.Fatal(err)
			}
			if got := string(plan.Files[tc.wantFile].New); !strings.Contains(got, tc.want) {
				t.Errorf("%s:\n%s\nfinding: %+v", tc.wantFile, got, plan.Findings[0])
			}
		})
	}
}

// With hosts outside the check, a pinned literal is not changed.
func TestCodifyPackagePinProtected(t *testing.T) {
	root := writeProject(t, map[string]string{"site.yml": "---\n- hosts: all\n  roles:\n    - app\n",
		"roles/app/tasks/main.yml": "---\n- name: Tools\n  ansible.builtin.apt:\n    name: nginx=1.22.1-9\n"})
	place := filepath.Join(root, "roles", "app", "tasks", "main.yml") + ":2"
	task := TaskResult{Name: "Tools", Action: "ansible.builtin.apt", Role: "app", Changed: true, Path: place, Args: map[string]string{"name": "nginx=1.22.1-9"}}
	ref := taskRef(task, "")
	h := CodifyHost{Host: "web1", Tasks: []TaskResult{task}, Objects: &v1alpha1.ObjectList{Items: []v1alpha1.ObjectItem{
		obj("Package", "nginx", map[string]any{"version": "1.24.0-1"}),
	}}, Check: HostCheck{Objects: []CheckedObject{{ID: "Package/nginx", State: StateDrifted, Task: &ref}}}}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Plays: []ScanPlay{{Hosts: []string{"web1", "web2"}, Tasks: []string{place}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Files) != 0 || !strings.Contains(plan.Findings[0].NotPatched, "also used by web2") {
		t.Errorf("edited %v; not patched: %q", plan.Edited(), plan.Findings[0].NotPatched)
	}
}

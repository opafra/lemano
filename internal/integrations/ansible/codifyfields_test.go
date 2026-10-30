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

const fieldTasks = `---
- name: Run the app
  ansible.builtin.service:
    name: app
    enabled: yes
    state: started

- name: Tune the kernel
  ansible.posix.sysctl:
    name: vm.swappiness
    value: "{{ app_swappiness }}"
`

// Drifted fields of services and kernel settings are set in the task, or
// where the variable is defined, written as the file writes its values.
func TestCodifyDriftedFields(t *testing.T) {
	root := t.TempDir()
	for p, s := range map[string]string{
		"site.yml":                    "---\n- hosts: all\n  roles:\n    - app\n",
		"roles/app/tasks/main.yml":    fieldTasks,
		"roles/app/defaults/main.yml": "---\napp_swappiness: 10\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tasks := filepath.Join(root, "roles", "app", "tasks", "main.yml")
	svc := TaskResult{Name: "Run the app", Action: "ansible.builtin.service", Role: "app", Changed: true, Path: tasks + ":2",
		Args: map[string]string{"name": "app", "enabled": "true", "state": "started"}}
	sys := TaskResult{Name: "Tune the kernel", Action: "ansible.posix.sysctl", Role: "app", Changed: true, Path: tasks + ":8",
		Args: map[string]string{"name": "vm.swappiness", "value": "10"}}
	h := CodifyHost{Host: "web1", Tasks: []TaskResult{svc, sys}, Objects: &v1alpha1.ObjectList{Items: []v1alpha1.ObjectItem{
		obj("Service", "app", map[string]any{"unitFileState": "disabled", "activeState": "inactive"}),
		obj("Sysctl", "vm.swappiness", map[string]any{"persisted": "30", "live": "30"}),
	}}}
	r1, r2 := taskRef(svc, ""), taskRef(sys, "")
	h.Check.Objects = []CheckedObject{{ID: "Service/app", State: StateDrifted, Task: &r1}, {ID: "Sysctl/vm.swappiness", State: StateDrifted, Task: &r2}}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
	if err != nil {
		t.Fatal(err)
	}
	got := string(plan.Files["roles/app/tasks/main.yml"].New)
	if !strings.Contains(got, "    enabled: no\n    state: stopped\n") {
		t.Errorf("tasks:\n%s", got)
	}
	if d := string(plan.Files["roles/app/defaults/main.yml"].New); d != "---\napp_swappiness: 30\n" {
		t.Errorf("defaults:\n%s", d)
	}
	for _, f := range plan.Findings {
		if f.NotPatched != "" {
			t.Errorf("%s: %s", f.ID, f.NotPatched)
		}
	}
}

// A value set per host keeps the type of the value it overrides.
func TestCodifyHostVarsKeepTheType(t *testing.T) {
	if v := typed("30", "!!int"); v != int64(30) {
		t.Errorf("int: %#v", v)
	}
	if v := typed("false", "!!bool"); v != false {
		t.Errorf("bool: %#v", v)
	}
	if v := typed("30", "!!str"); v != "30" {
		t.Errorf("str: %#v", v)
	}
	if s := yamlText(omap{{"app_port", typed("9090", "!!int")}}); s != "app_port: 9090\n" {
		t.Errorf("written as %q", s)
	}
}

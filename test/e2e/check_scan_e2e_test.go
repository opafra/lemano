// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The scan sees the tasks that run for real in check mode wherever the
// run finds them: a role's tasks_from file, an include's apply, a
// templated check_mode, a role's handlers. It refuses before connecting
// to any host, so the inventory names a host no test reaches.
func TestAnsibleCheckScanSeesHiddenRealTasks(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	e := newEnv(t)
	w := newRecordWorld(t, e, `all:
  hosts:
    nowhere:
      ansible_host: 192.0.2.10
`)
	files := map[string]string{
		"site.yml": `- hosts: "{{ group | default('all') }}"
  gather_facts: false
  vars:
    cm: false
  roles:
    - h
  tasks:
    - name: Pick a file
      ansible.builtin.include_role:
        name: r
        tasks_from: other
    - name: Apply
      ansible.builtin.include_tasks:
        file: sub.yml
        apply:
          check_mode: false
    - name: Templated
      ansible.builtin.command: "true"
      check_mode: "{{ cm }}"
`,
		"sub.yml":                    "- name: Inner\n  ansible.builtin.command: \"true\"\n",
		"roles/r/tasks/main.yml":     "- name: Safe\n  ansible.builtin.debug: {msg: hi}\n",
		"roles/r/tasks/other.yml":    "- name: Real in tasks_from\n  ansible.builtin.command: \"true\"\n  check_mode: false\n",
		"roles/h/tasks/main.yml":     "- name: Nothing\n  ansible.builtin.debug: {msg: hi}\n",
		"roles/h/handlers/main.yml":  "- name: Real handler\n  ansible.builtin.command: \"true\"\n  check_mode: false\n",
		"group_vars/all/nothing.yml": "x: 1\n",
	}
	for name, body := range files {
		p := filepath.Join(w.dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")
	refused := e.expect(2, "ansible", "check", filepath.Join(w.dir, "site.yml"), "-i", inv, "-e", "group=all")
	t.Logf("lemano ansible check site.yml:\n%s", refused.Stderr)
	for _, s := range []string{`task "r : Real in tasks_from"`, `task "Apply"`, `task "Templated"`, `task "h : Real handler"`,
		"add --allow-unsafe-tasks"} {
		if !strings.Contains(refused.Stderr, s) {
			t.Errorf("refusal lacks %q", s)
		}
	}
	if strings.Contains(refused.Stderr, "Inner") || strings.Contains(refused.Stderr, "Safe") {
		t.Errorf("a task that does not run for real is named")
	}
}

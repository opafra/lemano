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

// A forgotten sshd drop-in goes to the role whose tasks manage the sshd
// service, not to a new role.
func TestCodifySshdDropInGoesToTheSshRole(t *testing.T) {
	root := t.TempDir()
	for p, s := range map[string]string{
		"site.yml":                  "---\n- hosts: all\n  roles:\n    - base\n    - ssh\n",
		"roles/base/tasks/main.yml": "---\n- name: Tools\n  ansible.builtin.package:\n    name: curl\n",
		"roles/ssh/tasks/main.yml":  "---\n- name: Run sshd\n  ansible.builtin.service:\n    name: sshd\n    state: started\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tasks := []TaskResult{
		{Name: "Tools", Action: "ansible.builtin.package", Role: "base", Path: filepath.Join(root, "roles", "base", "tasks", "main.yml") + ":2",
			Args: map[string]string{"name": "curl"}},
		{Name: "Run sshd", Action: "ansible.builtin.service", Role: "ssh", Path: filepath.Join(root, "roles", "ssh", "tasks", "main.yml") + ":2",
			Args: map[string]string{"name": "sshd", "state": "started"}},
	}
	const dropIn = "/etc/ssh/sshd_config.d/10-port.conf"
	h := CodifyHost{Host: "web1", Tasks: tasks, Objects: &v1alpha1.ObjectList{Items: []v1alpha1.ObjectItem{file(dropIn, "0644", "none", false)}},
		Contents: map[string]v1alpha1.FileContent{dropIn: {Data: []byte("Port 2222\n")}},
		Check:    HostCheck{Objects: []CheckedObject{{ID: "File/" + dropIn, State: StateForgotten}}}}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
	if err != nil {
		t.Fatal(err)
	}
	got := string(plan.Files["roles/ssh/tasks/main.yml"].New)
	if !strings.Contains(got, "dest: "+dropIn) || string(plan.Files["roles/ssh/files/10-port.conf"].New) != "Port 2222\n" {
		t.Errorf("the drop-in is not in the ssh role: %v\n%s", plan.Edited(), got)
	}
	if _, ok := plan.Files["roles/base/tasks/main.yml"]; ok {
		t.Error("the drop-in went to another role")
	}
}

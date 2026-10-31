// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

const codifyTasks = `---
- name: Install packages
  ansible.builtin.package:
    name:
      - curl
      - telnet
    state: present

- name: Write the config
  ansible.builtin.template:
    src: app.conf.j2
    dest: /etc/app/app.conf
    mode: "0644"

- name: Copy the motd
  ansible.builtin.copy:
    src: motd
    dest: /etc/motd
    mode: 0644   # everyone reads it
`

// codifyProject writes a small project and returns its folder.
func codifyProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for p, s := range map[string]string{
		"site.yml":                        "---\n- hosts: all\n  roles:\n    - app\n",
		"roles/app/tasks/main.yml":        codifyTasks,
		"roles/app/defaults/main.yml":     "---\napp_port: 8080  # the port\n",
		"roles/app/templates/app.conf.j2": "# managed\nlisten {{ app_port }}\nworkers 4\n",
		"roles/app/files/motd":            "Hello\n",
	} {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func codifyTask(root, name, action string, line int, args map[string]string) TaskResult {
	return TaskResult{Name: name, Action: action, Role: "app", Changed: true, Args: args,
		Path: filepath.Join(root, "roles", "app", "tasks", "main.yml") + ":" + strconv.Itoa(line)}
}

// codifyHost is web1 after hand changes: the template's port and a
// literal line, the motd's mode and text, telnet removed, htop and a
// config file added.
func codifyHost(root, host string, port string) CodifyHost {
	tasks := []TaskResult{
		codifyTask(root, "Install packages", "ansible.builtin.package", 2, map[string]string{"name": "curl,telnet", "state": "present"}),
		codifyTask(root, "Write the config", "ansible.builtin.template", 9, map[string]string{"src": "app.conf.j2", "dest": "/etc/app/app.conf", "mode": "0644"}),
		codifyTask(root, "Copy the motd", "ansible.builtin.copy", 15, map[string]string{"src": "motd", "dest": "/etc/motd", "mode": "0644"}),
	}
	tasks[1].After = "# managed\nlisten 8080\nworkers 4\n"
	objs := &v1alpha1.ObjectList{Target: host, Items: []v1alpha1.ObjectItem{
		obj("Package", "curl", map[string]any{"manual": true}),
		obj("Package", "htop", map[string]any{"manual": true}),
		file("/etc/app/app.conf", "0644", "none", false),
		file("/etc/motd", "0600", "none", false),
		file("/etc/app/extra.conf", "0644", "none", false),
	}}
	var objects []CheckedObject
	for _, o := range []struct{ id, state string }{
		{"Package/curl", StateInSync}, {"Package/telnet", StateMissing}, {"File//etc/app/app.conf", StateDrifted},
		{"File//etc/motd", StateDrifted}, {"Package/htop", StateForgotten}, {"File//etc/app/extra.conf", StateForgotten},
	} {
		co := CheckedObject{ID: o.id, State: o.state}
		for i := range tasks {
			claims, _ := Claims(tasks[i])
			for _, c := range claims {
				if c.ID != "" && c.Kind+"/"+c.ID == o.id {
					ref := taskRef(tasks[i], "")
					co.Task = &ref
				}
			}
		}
		objects = append(objects, co)
	}
	return CodifyHost{Host: host, Objects: objs, Tasks: tasks, Check: HostCheck{Host: host, Objects: objects},
		Contents: map[string]v1alpha1.FileContent{
			"/etc/app/app.conf":   {Data: []byte("# managed\nlisten " + port + "\nworkers 8\n")},
			"/etc/motd":           {Reason: v1alpha1.ContentNotShownRestricted},
			"/etc/app/extra.conf": {Data: []byte("debug = false\n")},
		},
		Hidden: map[string]v1alpha1.FileContent{"/etc/motd": {Data: []byte("Hello again\n")}}}
}

func TestCodifyEditsInPlace(t *testing.T) {
	root := codifyProject(t)
	plan, err := Codify([]CodifyHost{codifyHost(root, "web1", "9090")},
		CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for p, fe := range plan.Files {
		got[p] = string(fe.New)
	}
	want := map[string]string{
		"roles/app/defaults/main.yml":     "---\napp_port: 9090  # the port\n",
		"roles/app/templates/app.conf.j2": "# managed\nlisten {{ app_port }}\nworkers 8\n",
		"roles/app/files/extra.conf":      "debug = false\n",
	}
	for p, w := range want {
		if got[p] != w {
			t.Errorf("%s:\n%s\nwant:\n%s", p, got[p], w)
		}
	}
	tasks := got["roles/app/tasks/main.yml"]
	for _, s := range []string{
		"    name:\n      - curl\n    state: present\n",     // telnet removed
		"    mode: 0600   # everyone reads it\n",            // the motd's mode, comment kept
		"- name: Install the packages kept on the server\n", // htop added
		"      - htop\n",
		"    src: extra.conf\n    dest: /etc/app/extra.conf\n", // the forgotten file
	} {
		if !strings.Contains(tasks, s) {
			t.Errorf("tasks file lacks %q:\n%s", s, tasks)
		}
	}
	if strings.Contains(tasks, "telnet") {
		t.Errorf("telnet still in the tasks:\n%s", tasks)
	}
	if _, ok := plan.Files["roles/app/files/motd"]; ok {
		t.Error("the motd, whose content is not shown, was replaced")
	}
	text := CodifyText(plan, []CodifyHost{codifyHost(root, "web1", "9090")}, []string{"site.yml"})
	for _, s := range []string{"-listen 8080", "+listen 9090", "roles/app/defaults/main.yml:2 app_port (defined there, confirmed)",
		"roles/app/templates/app.conf.j2:3 (a literal line)", "content changed (not shown: only some users can read the file)"} {
		if !strings.Contains(text, s) {
			t.Errorf("preview lacks %q:\n%s", s, text)
		}
	}
	patch := Patch(plan)
	if !strings.Contains(patch, "--- a/roles/app/defaults/main.yml\n+++ b/roles/app/defaults/main.yml\n") ||
		!strings.Contains(patch, "--- /dev/null\n+++ b/roles/app/files/extra.conf\n@@ -0,0 +1 @@\n+debug = false\n") {
		t.Errorf("patch:\n%s", patch)
	}
	head, _, _ := strings.Cut(patch, "--- ")
	if !strings.Contains(head, "drifted   File//etc/app/app.conf (role app) on web1") {
		t.Errorf("patch head lacks the findings:\n%s", head)
	}
}

func TestCodifySkipLeavesFindingsOut(t *testing.T) {
	root := codifyProject(t)
	plan, err := Codify([]CodifyHost{codifyHost(root, "web1", "9090")}, CodifyOptions{Root: root,
		Playbooks: []string{filepath.Join(root, "site.yml")}, Skip: []string{"htop", "File//etc/app/app.conf"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plan.Files["roles/app/tasks/main.yml"].New), "htop") {
		t.Error("a skipped package is in the edits")
	}
	if _, ok := plan.Files["roles/app/defaults/main.yml"]; ok {
		t.Error("a skipped file's variable is edited")
	}
	if strings.Contains(Patch(plan), "htop") {
		t.Error("a skipped finding is in the patch")
	}
}

// A value that differs on one host goes to that host's host_vars; a
// package missing on one host only is not removed.
func TestCodifyTwoHosts(t *testing.T) {
	root := codifyProject(t)
	a, b := codifyHost(root, "web1", "8080"), codifyHost(root, "web2", "9090")
	a.Check.Objects[1].State = StateInSync // telnet present on web1
	a.Contents["/etc/app/app.conf"] = v1alpha1.FileContent{Data: []byte("# managed\nlisten 8080\nworkers 4\n")}
	a.Check.Objects[2].State = StateInSync
	plan, err := Codify([]CodifyHost{a, b}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
	if err != nil {
		t.Fatal(err)
	}
	if hv := string(plan.Files["host_vars/web2.yml"].New); !strings.Contains(hv, "app_port: \"9090\"") && !strings.Contains(hv, "app_port: 9090") {
		t.Errorf("host_vars/web2.yml:\n%s", hv)
	}
	if fe, ok := plan.Files["roles/app/tasks/main.yml"]; ok && !strings.Contains(string(fe.New), "      - telnet\n") {
		t.Error("telnet, missing on one host only, was removed")
	}
	for _, f := range plan.Findings {
		if f.ID == "Package/telnet" && !strings.Contains(f.NotPatched, "missing on 1 of the 2 hosts") {
			t.Errorf("telnet: %+v", f)
		}
	}
}

// A role installed outside the project is never edited.
func TestCodifyNeverEditsAnOutsideRole(t *testing.T) {
	root := codifyProject(t)
	outside := codifyProject(t)
	h := codifyHost(outside, "web1", "9090")
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Only: []string{"File//etc/motd", "Package/telnet"}})
	if err != nil {
		t.Fatal(err)
	}
	for p := range plan.Files {
		t.Errorf("edited %s", p)
	}
	for _, f := range plan.Findings {
		if !f.Left && !strings.Contains(f.NotPatched, "installed outside the project") {
			t.Errorf("%s: %q", f.ID, f.NotPatched)
		}
	}
}

// An origin hint is trusted only when the file holds the key with the
// value at that line.
func TestCodifyConfirmsTheOriginHint(t *testing.T) {
	root := codifyProject(t)
	c := &codifier{opts: CodifyOptions{Root: root}, created: map[string][]byte{}}
	defaults := filepath.Join(root, "roles", "app", "defaults", "main.yml")
	if _, ok := c.confirmHint("app_port", "8080", defaults+":2"); !ok {
		t.Error("a right hint was not confirmed")
	}
	if _, ok := c.confirmHint("app_port", "8080", defaults+":1"); ok {
		t.Error("a hint at the wrong line was trusted")
	}
	if _, ok := c.confirmHint("app_port", "80", defaults+":2"); ok {
		t.Error("a hint whose value differs was trusted")
	}
}

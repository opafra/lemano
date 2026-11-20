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

// writeProject writes files into a new project folder.
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for p, s := range files {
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

// forgottenPackageHost is web1 with htop installed by hand, and a project
// whose roles install no package.
func forgottenPackageHost(root string) CodifyHost {
	return CodifyHost{Host: "web1", Objects: &v1alpha1.ObjectList{Items: []v1alpha1.ObjectItem{
		obj("Package", "htop", map[string]any{"manual": true}),
	}}, Check: HostCheck{Objects: []CheckedObject{{ID: "Package/htop", State: StateForgotten}}},
		Tasks: []TaskResult{{Name: "Hello", Action: "ansible.builtin.debug", Role: "app",
			Path: filepath.Join(root, "roles", "app", "tasks", "main.yml") + ":2"}}}
}

const twoPlays = `---
- name: Web
  hosts: web
  roles:
    - role: app
- name: Db
  hosts: db
  roles:
    - db
`

// A new role goes to the play whose hosts were all checked, in that
// play's style (a mapping here); when every play runs on hosts outside
// the check, nothing is added and the preview names them.
func TestCodifyNewRolePerPlay(t *testing.T) {
	files := map[string]string{
		"site.yml":                 twoPlays,
		"roles/app/tasks/main.yml": "---\n- name: Hello\n  ansible.builtin.debug:\n    msg: hi\n",
		"roles/db/tasks/main.yml":  "---\n- name: Db\n  ansible.builtin.debug:\n    msg: db\n",
	}
	root := writeProject(t, files)
	h := forgottenPackageHost(root)
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Plays: []ScanPlay{{Hosts: []string{"web1"}}, {Hosts: []string{"db1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	site := string(plan.Files["site.yml"].New)
	if !strings.Contains(site, "    - role: app\n    - role: packages\n- name: Db") {
		t.Errorf("site.yml:\n%s", site)
	}

	root = writeProject(t, files)
	h = forgottenPackageHost(root)
	plan, err = Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Plays: []ScanPlay{{Hosts: []string{"web1", "web2"}}, {Hosts: []string{"db1"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Files) != 0 {
		t.Errorf("edited %v while every play runs on hosts outside the check", plan.Edited())
	}
	if why := plan.Findings[0].NotPatched; !strings.Contains(why, "also used by web2, db1: not changed there") {
		t.Errorf("not patched: %q", why)
	}
}

// A plain list of role names gets a plain name.
func TestCodifyNewRolePlainStyle(t *testing.T) {
	root := writeProject(t, map[string]string{
		"site.yml":                 "---\n- hosts: all\n  roles:\n    - app\n",
		"roles/app/tasks/main.yml": "---\n- name: Hello\n  ansible.builtin.debug:\n    msg: hi\n",
	})
	plan, err := Codify([]CodifyHost{forgottenPackageHost(root)}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
	if err != nil {
		t.Fatal(err)
	}
	if site := string(plan.Files["site.yml"].New); !strings.HasSuffix(site, "    - app\n    - packages\n") {
		t.Errorf("site.yml:\n%s", site)
	}
}

// An existing role whose plays run on hosts outside the check gets
// nothing added.
func TestCodifyForgottenIntoASharedRole(t *testing.T) {
	root := codifyProject(t)
	h := codifyHost(root, "web1", "9090")
	tasks := filepath.Join(root, "roles", "app", "tasks", "main.yml")
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Only: []string{"htop"}, Plays: []ScanPlay{{Hosts: []string{"web1", "web2"}, Tasks: []string{tasks + ":2"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Files) != 0 {
		t.Errorf("edited %v", plan.Edited())
	}
	for _, f := range plan.Findings {
		if f.ID == "Package/htop" && !strings.Contains(f.NotPatched, "the role app is also used by web2: not changed there") {
			t.Errorf("htop: %q", f.NotPatched)
		}
	}
}

// The export writes the selected objects alone: forgotten objects
// left out by --skip (a key, a sudo rule) and a setting the project
// already manages are not merged into the user's roles.
func TestCodifyExportWritesTheSelectedAlone(t *testing.T) {
	root := codifyProject(t)
	eh := fixtureHost("web1")
	h := CodifyHost{Host: "web1", Objects: eh.Objects, Contents: eh.Contents, Check: HostCheck{Host: "web1", Objects: []CheckedObject{
		{ID: "User/deploy", State: StateForgotten},
		{ID: "SshAuthorizedKey/deploy/SHA256:abc", State: StateForgotten},
		{ID: "Sysctl/vm.swappiness", State: StateInSync},
		{ID: "SudoRule//etc/sudoers.d/deploy", State: StateForgotten},
	}}}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")},
		Skip: []string{"SshAuthorizedKey/deploy/SHA256:abc", "SudoRule//etc/sudoers.d/deploy"}})
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for p, fe := range plan.Files {
		all += "=== " + p + "\n" + string(fe.New)
	}
	if !strings.Contains(all, "name: deploy") {
		t.Errorf("the selected account is missing:\n%s", all)
	}
	for _, s := range []string{"authorized_key", "SHA256:abc", "vm.swappiness", "sudoers", "roles/system", "nginx"} {
		if strings.Contains(all, s) {
			t.Errorf("an object outside the selection was written (%q):\n%s", s, all)
		}
	}
}

// A forgotten service's state goes into its role, after the task that
// enables it: the project's own play decides when the role runs.
func TestCodifyServiceKeepsItsState(t *testing.T) {
	root := writeProject(t, map[string]string{
		"site.yml":                 "---\n- hosts: all\n  roles:\n    - app\n",
		"roles/app/tasks/main.yml": "---\n- name: Hello\n  ansible.builtin.debug:\n    msg: hi\n",
	})
	h := forgottenPackageHost(root)
	h.Objects.Items = []v1alpha1.ObjectItem{obj("Service", "worker", map[string]any{"fragmentPath": "/lib/systemd/system/worker.service",
		"unitFileState": "enabled", "activeState": "active"})}
	h.Check.Objects = []CheckedObject{{ID: "Service/worker", State: StateForgotten}}
	plan, err := Codify([]CodifyHost{h}, CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}})
	if err != nil {
		t.Fatal(err)
	}
	var tasks string
	for p, f := range plan.Files {
		if strings.HasSuffix(p, filepath.Join("worker", "tasks", "main.yml")) {
			tasks = string(f.New)
		}
	}
	enable, state := strings.Index(tasks, "Set whether worker starts at boot"), strings.Index(tasks, "Set the state of worker")
	if enable < 0 || state < enable {
		t.Errorf("the role's tasks (%q):\n%s", plan.Edited(), tasks)
	}
}

// ufw is enabled only when every rule and every default policy is in the
// roles or written by this run.
func TestUfwCoveredNeedsThePolicies(t *testing.T) {
	h := CodifyHost{Host: "web1", Objects: &v1alpha1.ObjectList{Items: []v1alpha1.ObjectItem{
		obj("FirewallRule", "in/tcp/22/", map[string]any{"entry": "rule", "backend": "ufw"}),
		obj("FirewallRule", "ufw/incoming", map[string]any{"entry": "policy", "backend": "ufw", "chain": "incoming"}),
		obj("FirewallRule", "ufw/outgoing", map[string]any{"entry": "policy", "backend": "ufw", "chain": "outgoing"}),
	}}, Check: HostCheck{Objects: []CheckedObject{{ID: "FirewallRule/in/tcp/22/", State: StateInSync}}}}
	c := &codifier{hosts: []CodifyHost{h}}
	if c.ufwCovered(map[string][]string{"web1": {"FirewallRule/ufw/incoming"}}) {
		t.Error("covered with the outgoing policy in no role")
	}
	if !c.ufwCovered(map[string][]string{"web1": {"FirewallRule/ufw/incoming", "FirewallRule/ufw/outgoing"}}) {
		t.Error("not covered with every rule and policy")
	}
}

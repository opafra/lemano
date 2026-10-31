// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

const appFile = "/etc/app/app.conf"

// lineProject writes a project whose role edits appFile with the given
// tasks, and returns its folder.
func lineProject(t *testing.T, tasks, defaults string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"site.yml":                 "---\n- hosts: all\n  roles:\n    - app\n",
		"roles/app/tasks/main.yml": tasks,
	}
	if defaults != "" {
		files["roles/app/defaults/main.yml"] = defaults
	}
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

// lineHost is a host whose appFile holds content, with the check-mode
// results of the named tasks of the role: args are what the plugin kept.
func lineHost(root, tasksText, host, content string, results map[string]map[string]string) CodifyHost {
	h := CodifyHost{Host: host, Objects: &v1alpha1.ObjectList{Target: host, Items: []v1alpha1.ObjectItem{file(appFile, "0644", "none", false)}},
		Contents: map[string]v1alpha1.FileContent{appFile: {Data: []byte(content)}}}
	co := CheckedObject{ID: "File/" + appFile, State: StateDrifted, Part: true}
	for name, args := range results {
		line := 0
		for i, l := range strings.Split(tasksText, "\n") {
			if strings.HasPrefix(l, "- name: "+name) {
				line = i + 1
			}
		}
		action := "ansible.builtin.lineinfile"
		if _, ok := args["block"]; ok {
			action = "ansible.builtin.blockinfile"
		}
		tr := TaskResult{Name: name, Action: action, Role: "app", Changed: true, Args: args,
			Path: filepath.Join(root, "roles", "app", "tasks", "main.yml") + ":" + strconv.Itoa(line)}
		h.Tasks = append(h.Tasks, tr)
		if co.Task == nil {
			ref := taskRef(tr, "")
			co.Task = &ref
		}
	}
	h.Check = HostCheck{Host: host, Objects: []CheckedObject{co}}
	return h
}

func codifyLines(t *testing.T, root string, opts func(*CodifyOptions), hosts ...CodifyHost) (*CodifyPlan, string) {
	t.Helper()
	o := CodifyOptions{Root: root, Playbooks: []string{filepath.Join(root, "site.yml")}}
	if opts != nil {
		opts(&o)
	}
	plan, err := Codify(hosts, o)
	if err != nil {
		t.Fatal(err)
	}
	text := CodifyText(plan, hosts, []string{"site.yml"})
	return plan, text + Patch(plan)
}

func appFinding(t *testing.T, plan *CodifyPlan) Finding {
	t.Helper()
	for _, f := range plan.Findings {
		if f.ID == "File/"+appFile {
			return f
		}
	}
	t.Fatalf("no finding for %s in %+v", appFile, plan.Findings)
	return Finding{}
}

func tasksOf(plan *CodifyPlan) string { return string(plan.Files["roles/app/tasks/main.yml"].New) }

const portTask = `---
- name: Set the port
  ansible.builtin.lineinfile:
    path: /etc/app/app.conf
    regexp: '^port'
    line: "port 80"   # the port
`

var portArgs = map[string]string{"path": appFile, "regexp": "^port", "line": "port 80", "state": "present"}

// The managed line changed on the server: the task's line is set to it,
// and the lines the role does not manage are neither reported nor
// touched.
func TestCodifyLineinfileSetsTheLine(t *testing.T) {
	root := lineProject(t, portTask, "")
	h := lineHost(root, portTask, "web1", "# app\nport 8080\nworkers 99\n", map[string]map[string]string{"Set the port": portArgs})
	plan, text := codifyLines(t, root, nil, h)
	if want := "    line: \"port 8080\"   # the port\n"; !strings.Contains(tasksOf(plan), want) {
		t.Errorf("tasks:\n%s\nwant %q", tasksOf(plan), want)
	}
	if f := appFinding(t, plan); f.NotPatched != "" || len(f.Edits) != 1 {
		t.Errorf("finding = %+v", f)
	}
	if strings.Contains(text, "workers") {
		t.Errorf("a line the role does not manage is in the output:\n%s", text)
	}
	if len(plan.Files) != 1 {
		t.Errorf("edited %v, want the tasks file only", plan.Edited())
	}
}

// A file in which only unmanaged lines changed has no finding: the check
// reports a lineinfile task that would change nothing as in sync.
func TestCodifyLineinfileUnmanagedLinesAreNotDrift(t *testing.T) {
	root := lineProject(t, portTask, "")
	h := lineHost(root, portTask, "web1", "port 80\nworkers 99\n", map[string]map[string]string{"Set the port": portArgs})
	h.Check.Objects[0].State = StateInSync
	plan, _ := codifyLines(t, root, nil, h)
	if len(plan.Findings) != 0 || len(plan.Files) != 0 {
		t.Errorf("findings %+v, files %v", plan.Findings, plan.Edited())
	}
}

func TestCodifyLineinfileListsWhatItCannotDecide(t *testing.T) {
	for name, tc := range map[string]struct{ content, why string }{
		"the regexp matches no line any more": {"# app\nPort=81\n", "no line of the file matches the task's regexp"},
		"several lines match":                 {"port 80\nport 81\n", "2 lines of the file match"},
	} {
		t.Run(name, func(t *testing.T) {
			root := lineProject(t, portTask, "")
			h := lineHost(root, portTask, "web1", tc.content, map[string]map[string]string{"Set the port": portArgs})
			plan, _ := codifyLines(t, root, nil, h)
			if f := appFinding(t, plan); !strings.Contains(f.NotPatched, tc.why) || len(f.Edits) != 0 {
				t.Errorf("finding = %+v, want not patched: %q", f, tc.why)
			}
			if len(plan.Files) != 0 {
				t.Errorf("edited %v", plan.Edited())
			}
		})
	}
}

// With no regexp, the line the task writes is the managed one: absent
// from the server, it cannot be replaced.
func TestCodifyLineinfileWithoutRegexp(t *testing.T) {
	tasks := "---\n- name: Keep the line\n  ansible.builtin.lineinfile:\n    path: /etc/app/app.conf\n    line: \"debug off\"\n"
	root := lineProject(t, tasks, "")
	h := lineHost(root, tasks, "web1", "debug on\n", map[string]map[string]string{"Keep the line": {"path": appFile, "line": "debug off"}})
	plan, _ := codifyLines(t, root, nil, h)
	if f := appFinding(t, plan); !strings.Contains(f.NotPatched, "the task's line is not in the file") {
		t.Errorf("finding = %+v", f)
	}
}

// A line the task takes from a variable is changed where the variable is
// defined.
func TestCodifyLineinfileVariable(t *testing.T) {
	tasks := "---\n- name: Set the port\n  ansible.builtin.lineinfile:\n    path: /etc/app/app.conf\n    regexp: '^port'\n    line: \"{{ app_port_line }}\"\n"
	root := lineProject(t, tasks, "---\napp_port_line: port 80  # the line\n")
	args := map[string]string{"path": appFile, "regexp": "^port", "line": "port 80"}
	h := lineHost(root, tasks, "web1", "port 8080\n", map[string]map[string]string{"Set the port": args})
	plan, _ := codifyLines(t, root, nil, h)
	if got, want := string(plan.Files["roles/app/defaults/main.yml"].New), "---\napp_port_line: port 8080  # the line\n"; got != want {
		t.Errorf("defaults:\n%s\nwant:\n%s", got, want)
	}
	if _, ok := plan.Files["roles/app/tasks/main.yml"]; ok {
		t.Error("the task was edited, not its variable")
	}
}

// A task that removes a line the server holds is set to keep it, and the
// preview names the alternative.
func TestCodifyLineinfileAbsentButOnTheServer(t *testing.T) {
	tasks := "---\n- name: Drop the port\n  ansible.builtin.lineinfile:\n    path: /etc/app/app.conf\n    regexp: '^port'\n    state: absent\n"
	root := lineProject(t, tasks, "")
	args := map[string]string{"path": appFile, "regexp": "^port", "state": "absent"}
	h := lineHost(root, tasks, "web1", "port 8080\nworkers 4\n", map[string]map[string]string{"Drop the port": args})
	plan, text := codifyLines(t, root, nil, h)
	want := "---\n- name: Drop the port\n  ansible.builtin.lineinfile:\n    path: /etc/app/app.conf\n    regexp: '^port'\n    state: present\n    line: port 8080\n"
	if got := tasksOf(plan); got != want {
		t.Errorf("tasks:\n%s\nwant:\n%s", got, want)
	}
	if !strings.Contains(text, "or remove the task at roles/app/tasks/main.yml:2") {
		t.Errorf("the preview names no alternative:\n%s", text)
	}
}

const blockTask = `---
- name: Set the block
  ansible.builtin.blockinfile:
    path: /etc/app/app.conf
    block: |
      a = 1
      b = 2
    marker: "# {mark} app"   # kept
`

var blockArgs = map[string]string{"path": appFile, "block": "a = 1\nb = 2\n", "marker": "# {mark} app", "state": "present"}

const blockServer = "top\n# BEGIN app\na = 1\nb = 3\nc = 4\n# END app\nbottom\n"

func TestCodifyBlockinfileSetsTheBlock(t *testing.T) {
	root := lineProject(t, blockTask, "")
	h := lineHost(root, blockTask, "web1", blockServer, map[string]map[string]string{"Set the block": blockArgs})
	plan, text := codifyLines(t, root, nil, h)
	want := strings.Replace(blockTask, "      a = 1\n      b = 2\n", "      a = 1\n      b = 3\n      c = 4\n", 1)
	if got := tasksOf(plan); got != want {
		t.Errorf("tasks:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(text, "top") || strings.Contains(text, "bottom") {
		t.Errorf("lines outside the block are in the output:\n%s", text)
	}
}

// Custom markers are read from the task, with their defaults.
func TestCodifyBlockinfileMarkers(t *testing.T) {
	tasks := "---\n- name: Set the block\n  ansible.builtin.blockinfile:\n    path: /etc/app/app.conf\n    marker_begin: START\n    block: |\n      a\n"
	root := lineProject(t, tasks, "")
	args := map[string]string{"path": appFile, "block": "a\n", "marker_begin": "START"}
	h := lineHost(root, tasks, "web1", "# START ANSIBLE MANAGED BLOCK\nb\n# END ANSIBLE MANAGED BLOCK\n", map[string]map[string]string{"Set the block": args})
	plan, _ := codifyLines(t, root, nil, h)
	if got, want := tasksOf(plan), strings.Replace(tasks, "      a\n", "      b\n", 1); got != want {
		t.Errorf("tasks:\n%s\nwant:\n%s", got, want)
	}
}

func TestCodifyBlockinfileListsMarkersMissingOrDoubled(t *testing.T) {
	for name, content := range map[string]string{
		"missing":      "top\n",
		"doubled":      "# BEGIN app\na\n# END app\n# BEGIN app\nb\n# END app\n",
		"out of order": "# END app\na\n# BEGIN app\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := lineProject(t, blockTask, "")
			h := lineHost(root, blockTask, "web1", content, map[string]map[string]string{"Set the block": blockArgs})
			plan, _ := codifyLines(t, root, nil, h)
			if f := appFinding(t, plan); !strings.Contains(f.NotPatched, "exactly once each") || len(plan.Files) != 0 {
				t.Errorf("finding = %+v, files %v", f, plan.Edited())
			}
		})
	}
}

// A block from a variable is changed where the variable is defined, in its
// own block scalar.
func TestCodifyBlockinfileVariable(t *testing.T) {
	tasks := "---\n- name: Set the block\n  ansible.builtin.blockinfile:\n    path: /etc/app/app.conf\n    block: \"{{ app_block }}\"\n    marker: \"# {mark} app\"\n"
	root := lineProject(t, tasks, "---\napp_block: |-\n  a = 1\n  b = 2\nother: 1\n")
	args := map[string]string{"path": appFile, "block": "a = 1\nb = 2", "marker": "# {mark} app"}
	h := lineHost(root, tasks, "web1", blockServer, map[string]map[string]string{"Set the block": args})
	plan, _ := codifyLines(t, root, nil, h)
	if got, want := string(plan.Files["roles/app/defaults/main.yml"].New), "---\napp_block: |-\n  a = 1\n  b = 3\n  c = 4\nother: 1\n"; got != want {
		t.Errorf("defaults:\n%s\nwant:\n%s", got, want)
	}
}

// A block that differs between hosts is not written to host_vars: it is
// listed.
func TestCodifyBlockinfileDifferingHostsAreListed(t *testing.T) {
	root := lineProject(t, blockTask, "")
	a := lineHost(root, blockTask, "web1", blockServer, map[string]map[string]string{"Set the block": blockArgs})
	b := lineHost(root, blockTask, "web2", strings.Replace(blockServer, "c = 4", "c = 5", 1), map[string]map[string]string{"Set the block": blockArgs})
	plan, _ := codifyLines(t, root, nil, a, b)
	if f := appFinding(t, plan); f.NotPatched == "" {
		t.Errorf("finding = %+v, want it listed", f)
	}
	if len(plan.Files) != 0 {
		t.Errorf("edited %v", plan.Edited())
	}
}

const hiddenLine = "Banner s3cr3t-hidden-banner"

func hiddenHost(root, tasks string) CodifyHost {
	h := lineHost(root, tasks, "web1", "", map[string]map[string]string{"Set the port": {"path": appFile, "regexp": "^port", "state": "present"}})
	h.Contents[appFile] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownRestricted}
	h.Secrets = map[string]v1alpha1.FileContent{appFile: {Data: []byte("port " + hiddenLine + "\n")}}
	return h
}

func noHiddenLine(t *testing.T, plan *CodifyPlan, text string) {
	t.Helper()
	all := text + Patch(plan)
	for _, fe := range plan.Files {
		all += string(fe.New)
	}
	j, _ := json.Marshal(plan.Findings)
	all += string(j)
	if strings.Contains(all, "s3cr3t") {
		t.Errorf("the hidden line is in the output:\n%s", all)
	}
}

// The lines of a file whose content is not shown are never written in
// plain text: listed without --with-secrets, a Vault value with it.
func TestCodifyLineinfileHiddenFile(t *testing.T) {
	root := lineProject(t, portTask, "")
	plan, text := codifyLines(t, root, nil, hiddenHost(root, portTask))
	if f := appFinding(t, plan); !strings.Contains(f.NotPatched, "the file may hold secrets: change it by hand") || len(plan.Files) != 0 {
		t.Errorf("finding = %+v, files %v", f, plan.Edited())
	}
	noHiddenLine(t, plan, text)

	plan, text = codifyLines(t, root, func(o *CodifyOptions) {
		o.Vault = func(b []byte) (string, error) { return VaultEncrypt([]byte("correct horse"), b) }
	}, hiddenHost(root, portTask))
	got := tasksOf(plan)
	if !strings.Contains(got, "    line: !vault |  # the port\n      $ANSIBLE_VAULT;1.1;AES256\n") {
		t.Errorf("tasks:\n%s", got)
	}
	noHiddenLine(t, plan, text)
	if f := appFinding(t, plan); !strings.Contains(strings.Join(f.Changes, ";"), "line: changed (value not shown)") {
		t.Errorf("changes = %v", f.Changes)
	}
}

// With --with-secrets, a value that differs between hosts is not written.
func TestCodifyLineinfileHiddenFileDifferingHosts(t *testing.T) {
	root := lineProject(t, portTask, "")
	a, b := hiddenHost(root, portTask), hiddenHost(root, portTask)
	b.Host = "web2"
	b.Secrets = map[string]v1alpha1.FileContent{appFile: {Data: []byte("port another-s3cr3t\n")}}
	plan, text := codifyLines(t, root, func(o *CodifyOptions) {
		o.Vault = func(b []byte) (string, error) { return VaultEncrypt([]byte("correct horse"), b) }
	}, a, b)
	if len(plan.Files) != 0 {
		t.Errorf("edited %v", plan.Edited())
	}
	noHiddenLine(t, plan, text)
}

// A role installed outside the project is never edited.
func TestCodifyLineinfileOutsideTheProject(t *testing.T) {
	outside := lineProject(t, portTask, "")
	root := lineProject(t, portTask, "")
	h := lineHost(outside, portTask, "web1", "port 8080\n", map[string]map[string]string{"Set the port": portArgs})
	plan, _ := codifyLines(t, root, nil, h)
	if f := appFinding(t, plan); !strings.Contains(f.NotPatched, "installed outside the project") || len(plan.Files) != 0 {
		t.Errorf("finding = %+v", f)
	}
}

const varBlockTasks = "---\n- name: Set the block\n  ansible.builtin.blockinfile:\n    path: /etc/app/app.conf\n    block: \"{{ app_block }}\"\n    marker: \"# {mark} app\"\n"

func varBlockHosts(root string) (CodifyHost, CodifyHost) {
	args := map[string]string{"path": appFile, "block": "a = 1\nb = 2", "marker": "# {mark} app"}
	a := lineHost(root, varBlockTasks, "web1", blockServer, map[string]map[string]string{"Set the block": args})
	b := lineHost(root, varBlockTasks, "web2", strings.Replace(blockServer, "c = 4", "c = 5\n  indented: yes", 1), map[string]map[string]string{"Set the block": args})
	return a, b
}

// A block that differs between hosts, taken from a variable, goes to each
// host's host_vars as a block scalar holding the server's text exactly;
// the file parses back to those texts.
func TestCodifyBlockinfileDifferingHostsGoToHostVars(t *testing.T) {
	root := lineProject(t, varBlockTasks, "---\napp_block: |\n  a = 1\n  b = 2\n")
	a, b := varBlockHosts(root)
	plan, _ := codifyLines(t, root, nil, a, b)
	for host, want := range map[string]string{
		"web1": "a = 1\nb = 3\nc = 4\n",
		"web2": "a = 1\nb = 3\nc = 5\n  indented: yes\n",
	} {
		src := string(plan.Files["host_vars/"+host+".yml"].New)
		if !strings.Contains(src, "app_block: |\n") {
			t.Errorf("host_vars/%s.yml:\n%s", host, src)
		}
		var vars map[string]string
		if err := yaml.Unmarshal([]byte(src), &vars); err != nil {
			t.Fatalf("host_vars/%s.yml does not parse: %v\n%s", host, err, src)
		}
		if vars["app_block"] != want {
			t.Errorf("host_vars/%s.yml holds %q, want %q", host, vars["app_block"], want)
		}
	}
	if _, ok := plan.Files["roles/app/defaults/main.yml"]; ok {
		t.Error("the role's default was edited for values that differ between hosts")
	}
}

// Hosts outside the check that run the task keep the role's value: the
// checked host's block goes to its host_vars alone, and the preview names
// the hosts left alone.
func TestCodifyBlockinfileLimitProtectsOtherHosts(t *testing.T) {
	root := lineProject(t, varBlockTasks, "---\napp_block: |\n  a = 1\n  b = 2\n")
	a, _ := varBlockHosts(root)
	plan, text := codifyLines(t, root, func(o *CodifyOptions) {
		o.Plays = []ScanPlay{{Hosts: []string{"web1", "web9"}, Tasks: []string{a.Tasks[0].Path}}}
	}, a)
	if _, ok := plan.Files["roles/app/defaults/main.yml"]; ok {
		t.Error("the default shared with web9 was edited")
	}
	if !strings.Contains(string(plan.Files["host_vars/web1.yml"].New), "app_block: |\n  a = 1\n  b = 3\n  c = 4\n") {
		t.Errorf("host_vars/web1.yml:\n%s", plan.Files["host_vars/web1.yml"].New)
	}
	if !strings.Contains(text, "also used by web9: not changed there") {
		t.Errorf("preview:\n%s", text)
	}
}

// A literal block of a task that hosts with other blocks also run is not
// turned into a variable: it is listed, with the reason.
func TestCodifyBlockinfileSharedLiteralIsListed(t *testing.T) {
	root := lineProject(t, blockTask, "")
	a := lineHost(root, blockTask, "web1", blockServer, map[string]map[string]string{"Set the block": blockArgs})
	b := lineHost(root, blockTask, "web2", strings.Replace(blockServer, "c = 4", "c = 5", 1), map[string]map[string]string{"Set the block": blockArgs})
	plan, _ := codifyLines(t, root, nil, a, b)
	if f := appFinding(t, plan); !strings.Contains(f.NotPatched, "make it a variable") || len(plan.Files) != 0 {
		t.Errorf("finding = %+v, files %v", f, plan.Edited())
	}
}

// A host_vars file that already sets the variable as a one-line value
// cannot take a block: listed, nothing written.
func TestCodifyBlockinfileHostVarsSetAsOneLine(t *testing.T) {
	root := lineProject(t, varBlockTasks, "---\napp_block: |\n  a = 1\n  b = 2\n")
	if err := os.MkdirAll(filepath.Join(root, "host_vars"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "host_vars", "web1.yml"), []byte("app_block: one line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, b := varBlockHosts(root)
	plan, _ := codifyLines(t, root, nil, a, b)
	if f := appFinding(t, plan); !strings.Contains(f.NotPatched, "already sets app_block as a value on one line") || len(plan.Files) != 0 {
		t.Errorf("finding = %+v, files %v", f, plan.Edited())
	}
}

// With --with-secrets, a value that differs between hosts is a Vault
// value in each host's host_vars, never in plain text.
func TestCodifyHiddenFileDifferingHostsGoToHostVarsAsVault(t *testing.T) {
	tasks := "---\n- name: Set the port\n  ansible.builtin.lineinfile:\n    path: /etc/app/app.conf\n    regexp: '^port'\n    line: \"{{ app_port_line }}\"\n"
	root := lineProject(t, tasks, "---\napp_port_line: port 80\n")
	mk := func(host, secret string) CodifyHost {
		h := lineHost(root, tasks, host, "", map[string]map[string]string{"Set the port": {"path": appFile, "regexp": "^port", "state": "present"}})
		h.Contents[appFile] = v1alpha1.FileContent{Reason: v1alpha1.ContentNotShownRestricted}
		h.Secrets = map[string]v1alpha1.FileContent{appFile: {Data: []byte("port " + secret + "\n")}}
		return h
	}
	plan, text := codifyLines(t, root, func(o *CodifyOptions) {
		o.Vault = func(b []byte) (string, error) { return VaultEncrypt([]byte("correct horse"), b) }
	}, mk("web1", "s3cr3t-one"), mk("web2", "s3cr3t-two"))
	for _, host := range []string{"web1", "web2"} {
		if src := string(plan.Files["host_vars/"+host+".yml"].New); !strings.Contains(src, "app_port_line: !vault |\n") {
			t.Errorf("host_vars/%s.yml:\n%s", host, src)
		}
	}
	noHiddenLine(t, plan, text)
}

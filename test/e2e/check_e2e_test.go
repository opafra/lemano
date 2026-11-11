// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// checkDir is the folder the check's role manages on the host.
const checkDir = "/etc/lemano-e2e-check"

// checkHandFiles are what the test adds by hand: a cron file and a sudo
// rule that no task knows.
const (
	checkCronFile    = "/etc/cron.d/lemano-e2e-check"
	checkSudoersFile = "/etc/sudoers.d/lemano-e2e-check"
)

// copyCheckProject copies the playbooks and the role of testdata/check
// into the project.
func copyCheckProject(t *testing.T, w *recordWorld) {
	t.Helper()
	src := filepath.Join(repoRoot, "test", "e2e", "testdata", "check")
	err := filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(w.dir, rel), 0o700)
		}
		b, err := os.ReadFile(p) //nolint:gosec // the test data of this checkout
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(w.dir, rel), b, 0o600) //nolint:gosec // a file of the test's own folder
	})
	if err != nil {
		t.Fatal(err)
	}
}

func objectStates(t *testing.T, r command.CheckReport) map[string]string {
	t.Helper()
	if len(r.Hosts) != 1 {
		t.Fatalf("hosts compared: %+v, not compared: %+v", r.Hosts, r.NotRead)
	}
	got := map[string]string{}
	for _, o := range r.Hosts[0].Objects {
		got[o.ID] = o.State
	}
	return got
}

// TestAnsibleCheck applies a small role, then checks the host against it
// with lemano ansible check and with a native ansible-playbook --check:
// in sync after the apply; drifted (with who did it), missing and
// forgotten after hand changes; a shell task not tracked; unsafe tasks
// refused by the wrapper, then run with the flag; warned about, not
// refused, in a native run, with the comparison after the recap; --limit
// on both paths keeps an unreachable host out.
func TestAnsibleCheck(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky2)
	h := lab.host(t, hostRevertRocky2, nil)

	// Two dependencies are marked as installed by hand: cronie-anacron,
	// which the lab's image added after the system's install but before
	// the container's first boot, is part of the system image; libacl,
	// which came with the system, is counted too.
	const pkg, systemPkg = "cronie-anacron", "libacl"
	h.root("rpm -q " + pkg + " " + systemPkg + " >/dev/null")
	h.cleanup(fmt.Sprintf("rm -rf %s %s %s && dnf -C -q mark remove %s %s >/dev/null", checkDir, checkCronFile, checkSudoersFile, pkg, systemPkg))
	h.root(fmt.Sprintf("rm -rf %s %s %s", checkDir, checkCronFile, checkSudoersFile))

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf(`all:
  vars:
    check_dir: %[3]s
    ansible_user: lemano
    ansible_ssh_private_key_file: %[2]s
  hosts:
    rec:
      ansible_host: %[1]s
    elsewhere:
      ansible_host: 192.0.2.10
`, h.target.Host, key, checkDir))
	copyCheckProject(t, w)
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")
	site := filepath.Join(w.dir, "site.yml")
	unsafe := filepath.Join(w.dir, "unsafe.yml")

	// The apply, recorded: its generation becomes the baseline.
	out := w.run(nil, 0, "ansible-playbook", "--limit", "rec", "site.yml")
	t.Logf("ansible-playbook --limit rec site.yml:\n%s", out)
	// The first recorded run starts a full package check in the
	// background; it holds the target's lock, so the checks below wait
	// for it to end first.
	waitBackgroundFullCheck(t, e, "rec")

	// In sync. ansible.cfg enables a callback of the user's own and not
	// the plugin: the check adds the plugin and keeps the user's.
	w.write("ansible.cfg", fmt.Sprintf("[defaults]\ninventory = hosts.yml\nhost_key_checking = False\n"+
		"callbacks_enabled = e2e_marker\ncallback_plugins = %s\ncollections_path = %s\n", w.plugins, w.collections))
	r := e.expect(0, "ansible", "check", site, "-i", inv, "--limit", "rec", "-o", "json")
	if !strings.Contains(r.Stderr, "e2e_marker: the callback ansible.cfg enables ran") {
		t.Errorf("the callback ansible.cfg enables did not run:\n%s", r.Stderr)
	}
	w.config("lemano.lemano.record", false)
	var report command.CheckReport
	if err := json.Unmarshal([]byte(r.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, r.Stdout)
	}
	states := objectStates(t, report)
	for _, id := range []string{"File/" + checkDir + "/app.conf", "File/" + checkDir + "/extra.conf", "File/" + checkDir, "User/lemano"} {
		if states[id] != "inSync" {
			t.Errorf("%s is %q after the apply, want inSync", id, states[id])
		}
	}
	part := false
	for _, o := range report.Hosts[0].Objects {
		if o.ID == "File/"+checkDir+"/part.conf" {
			part = o.Part && o.State == "inSync"
		}
	}
	if !part {
		t.Errorf("part.conf is not in sync and managed in part: %+v", report.Hosts[0].Objects)
	}
	shell := false
	for _, nt := range report.Hosts[0].NotTracked {
		if nt.Name == "Reload the app" && nt.Why == "shell or command" && strings.HasSuffix(nt.Path, "main.yml:25") {
			shell = true
		}
	}
	if !shell {
		t.Errorf("the shell task is not listed as not tracked, with its place: %+v", report.Hosts[0].NotTracked)
	}

	// Hand changes: an edit, a removal, packages marked as installed by
	// hand, a cron file and a sudo rule.
	h.root(fmt.Sprintf(`printf 'by hand\n' >%[1]s/app.conf && rm %[1]s/extra.conf && dnf -C -q mark install %[2]s %[5]s >/dev/null
printf '17 3 * * * root /bin/true\n' >%[3]s
printf 'lemano ALL=(root) NOPASSWD: /usr/bin/true\n' >%[4]s && chmod 0440 %[4]s`, checkDir, pkg, checkCronFile, checkSudoersFile, systemPkg))

	text := e.expect(command.ExitChanged, "ansible", "check", site, "-i", inv, "--limit", "rec", "--detailed-exitcode")
	t.Logf("lemano ansible check site.yml --detailed-exitcode:\n%s", text.Stdout)
	for _, re := range []string{
		`(?m)^rec: \d+ in sync, 1 drifted, 1 missing, \d+ forgotten, 1 not tracked \(coverage \d+%\)$`,
		`(?m)^  drifted   File/` + checkDir + `/app.conf  role base, task "Deploy the app config" \(\S+main.yml:9\)  changed (by|since) `,
		`(?m)^      ~ /status/`,
		`(?m)^  missing   File/` + checkDir + `/extra.conf  role base, task "Deploy the extra config"`,
		`(?m)^  forgotten Cron/` + checkCronFile + `/\S+  a cron file owned by no package`,
		`(?m)^  forgotten SudoRule/` + checkSudoersFile + `  a sudo rule outside`,
		`(?m)^role base: 5 of 6 tasks map to objects \(83%\)$`,
	} {
		if !regexp.MustCompile(re).MatchString(text.Stdout) {
			t.Errorf("no match for %s", re)
		}
	}
	if strings.Contains(text.Stdout, "Package/"+pkg+" ") || !strings.Contains(text.Stdout, "Package (part of the system image (first installed before the first boot))") {
		t.Errorf("a package from the system image is listed, or not counted as such")
	}
	if strings.Contains(text.Stdout, "Package/"+systemPkg+" ") || !strings.Contains(text.Stdout, "Package (installed with the system)") {
		t.Errorf("a package that came with the system is listed, or not counted as such")
	}
	if strings.Contains(text.Stdout, "part.conf") {
		t.Errorf("a file managed in part is listed:\n%s", text.Stdout)
	}

	// Unsafe tasks: refused before anything runs, then run with the flag.
	refused := e.expect(2, "ansible", "check", unsafe, "-i", inv, "--limit", "rec")
	for _, s := range []string{`unsafe.yml:8: task "Write even in check mode" (ansible.builtin.copy) sets check_mode: false`,
		`unsafe.yml:14: task "Include by name" (ansible.builtin.include_tasks) includes a file whose name is templated`,
		"add --allow-unsafe-tasks"} {
		if !strings.Contains(refused.Stderr, s) {
			t.Errorf("refusal lacks %q:\n%s", s, refused.Stderr)
		}
	}
	if got := h.root("test -e " + checkDir + "/real.conf && echo yes || echo no"); strings.TrimSpace(got) != "no" {
		t.Fatal("the refused check ran the task")
	}
	allowed := e.expect(0, "ansible", "check", unsafe, "-i", inv, "--limit", "rec", "--allow-unsafe-tasks")
	t.Logf("lemano ansible check unsafe.yml --allow-unsafe-tasks:\n%s", allowed.Stdout)
	if !strings.Contains(allowed.Stdout, "warning: ran with --allow-unsafe-tasks") {
		t.Errorf("no warning for the tasks run:\n%s", allowed.Stdout)
	}
	h.root("rm -f " + checkDir + "/real.conf")

	// The native run: warned, not refused; the comparison after the
	// recap.
	native := w.run(nil, 0, "ansible-playbook", "--check", "--diff", "--limit", "rec", "unsafe.yml")
	t.Logf("ansible-playbook --check --diff --limit rec unsafe.yml:\n%s", native)
	recap := strings.Index(native, "PLAY RECAP")
	line := strings.Index(native, "lemano: rec: ")
	if recap < 0 || line < recap {
		t.Errorf("the comparison is not printed after the recap")
	}
	if !strings.Contains(native, `runs for real in check mode (check_mode: false)`) {
		t.Errorf("no warning for the task that runs for real")
	}
	if strings.Contains(native, "elsewhere") {
		t.Errorf("--limit did not keep the other host out")
	}
	native = w.run(nil, 0, "ansible-playbook", "--check", "--limit", "rec", "site.yml")
	t.Logf("ansible-playbook --check --limit rec site.yml:\n%s", native)
	if !regexp.MustCompile(`(?m)^lemano: rec: \d+ in sync, 1 drifted, 1 missing, \d+ forgotten, 1 not tracked`).MatchString(native) {
		t.Errorf("no comparison in the native run")
	}
	if !strings.Contains(native, "lemano: forgotten: managed by none of site.yml\n") ||
		strings.Count(native, "lemano: to see what no playbook manages, run lemano ansible check with all your playbooks") != 1 {
		t.Errorf("the native run does not name its scope, or does not give the hint once")
	}

	// A run that selects tasks by tag lists nothing as forgotten.
	tagged := w.run(nil, 0, "ansible-playbook", "--check", "--limit", "rec", "--tags", "all,app", "site.yml")
	t.Logf("ansible-playbook --check --limit rec --tags all,app site.yml:\n%s", tagged)
	if !strings.Contains(tagged, "lemano: forgotten: not listed, this run selected tasks by tag; coverage not computed\n") ||
		!regexp.MustCompile(`(?m)^lemano: rec: \d+ in sync, 1 drifted, 1 missing, 0 forgotten, 1 not tracked \(coverage n/a\)$`).MatchString(tagged) ||
		strings.Contains(tagged, "lemano:   forgotten ") || strings.Contains(tagged, "to see what no playbook manages") {
		t.Errorf("the tagged run lists forgotten objects or computes coverage")
	}

	// Two playbooks in one check: what the second manages is not
	// forgotten, and the scope names both.
	both := e.expect(command.ExitChanged, "ansible", "check", site, filepath.Join(w.dir, "users.yml"), "-i", inv, "--limit", "rec", "--detailed-exitcode")
	t.Logf("lemano ansible check site.yml users.yml:\n%s", both.Stdout)
	if !strings.HasPrefix(both.Stdout, "forgotten: managed by none of site.yml, users.yml\n") ||
		strings.Contains(both.Stdout, "forgotten SudoRule/"+checkSudoersFile) ||
		!regexp.MustCompile(`(?m)^role \(plays' own tasks\): 1 of 1 tasks map to objects`).MatchString(both.Stdout) {
		t.Errorf("the second playbook's sudo rule is forgotten, or the scope is not named")
	}
}

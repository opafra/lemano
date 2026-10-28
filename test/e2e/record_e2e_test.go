// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// These tests run real playbooks with the lemano.lemano.record callback
// against a revert host, which they change and put back.

// recordDir and recordSysctl are what the playbooks change on the host.
const (
	recordDir        = "/etc/lemano-e2e-record"
	recordSysctlFile = "/etc/sysctl.d/90-lemano-e2e-record.conf"
	recordSysctlKey  = "net.ipv4.conf.lo.accept_redirects"
)

// recordWorld is an Ansible project that records its runs with lemano.
type recordWorld struct {
	t   *testing.T
	e   *env
	dir string
	// collections is where the collection is installed; plugins the
	// callback_plugins folder of the single-file setup.
	collections, plugins string
}

// requirePlaybook skips a test that needs ansible-playbook and
// ansible-galaxy.
func requirePlaybook(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ansible-playbook", "ansible-galaxy"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("no %s on PATH: the tests that use a real Ansible run in the image of lab/images/ansible-runner", name)
		}
	}
	requireOpenSSH(t)
}

func newRecordWorld(t *testing.T, e *env, inventory string) *recordWorld {
	t.Helper()
	w := &recordWorld{t: t, e: e, dir: filepath.Join(filepath.Dir(e.home), "project")}
	w.collections = filepath.Join(w.dir, "collections")
	w.plugins = filepath.Join(w.dir, "callback_plugins")
	for _, d := range []string{w.dir, w.collections, w.plugins} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.write("hosts.yml", inventory)
	// Build the collection from the source and install the tarball, with
	// no network, as a user installs a release.
	src, err := filepath.Abs(filepath.Join(repoRoot, "integrations", "ansible", "collection"))
	if err != nil {
		t.Fatal(err)
	}
	build := filepath.Join(w.dir, "build")
	w.run(nil, 0, "ansible-galaxy", "collection", "build", src, "--output-path", build)
	tarballs, _ := filepath.Glob(filepath.Join(build, "lemano-lemano-*.tar.gz"))
	if len(tarballs) != 1 {
		t.Fatalf("collection build gave %v", tarballs)
	}
	w.run(nil, 0, "ansible-galaxy", "collection", "install", tarballs[0], "-p", w.collections)
	plugin, err := os.ReadFile(filepath.Join(src, "plugins", "callback", "record.py")) //nolint:gosec // the plugin of this checkout
	if err != nil {
		t.Fatal(err)
	}
	w.write("callback_plugins/record.py", string(plugin))
	w.config("lemano.lemano.record", false)
	return w
}

// config writes ansible.cfg enabling the callback named, from the
// installed collection or, with single, from callback_plugins/.
func (w *recordWorld) config(callback string, single bool) {
	w.t.Helper()
	extra := "collections_path = " + w.collections + "\n"
	if single {
		extra = "callback_plugins = " + w.plugins + "\n"
	}
	w.write("ansible.cfg", fmt.Sprintf(`[defaults]
inventory = hosts.yml
host_key_checking = False
callbacks_enabled = %s
%s`, callback, extra))
}

func (w *recordWorld) write(name, content string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(content), 0o600); err != nil { //nolint:gosec // a file of the test's own folder
		w.t.Fatal(err)
	}
}

// run runs an Ansible program in the project with lemano's environment,
// expects the exit code code and returns its output, both streams.
func (w *recordWorld) run(env []string, code int, name string, args ...string) string {
	w.t.Helper()
	cmd := exec.CommandContext(w.t.Context(), name, args...) //nolint:gosec // the test's own Ansible programs and arguments
	cmd.Dir = w.dir
	cmd.Env = append([]string{
		"HOME=" + w.e.home, "XDG_CONFIG_HOME=" + w.e.configHome, "XDG_DATA_HOME=" + w.e.dataHome,
		"PATH=" + filepath.Dir(binaryPath) + ":" + os.Getenv("PATH"), "LC_ALL=C.UTF-8", "ANSIBLE_CONFIG=" + filepath.Join(w.dir, "ansible.cfg"),
		"ANSIBLE_NOCOLOR=1",
	}, w.e.vars...)
	cmd.Env = append(cmd.Env, env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	got := 0
	if err != nil {
		got = codeOf(w.t, err)
	}
	if got != code {
		w.t.Fatalf("%s %s: exit %d, want %d:\n%s", name, strings.Join(args, " "), got, code, out.String())
	}
	return out.String()
}

// history returns the target's generations.
func recordHistory(e *env, name string) []v1alpha1.GenerationSummary {
	e.t.Helper()
	return decode[v1alpha1.History](e.t, e.expect(0, "history", name, "-o", "json")).Generations
}

func baselineSeq(e *env, name string) int64 {
	e.t.Helper()
	b := decode[v1alpha1.BaselineResponse](e.t, e.expect(0, "baseline", name, "--show", "-o", "json"))
	if b.Baseline == nil {
		return -1
	}
	return b.Baseline.Seq
}

func attributionOf(d v1alpha1.Diff, id string) *v1alpha1.Attribution {
	for i := range d.Attribution {
		if d.Attribution[i].ID == id {
			return &d.Attribution[i]
		}
	}
	return nil
}

const recordPlaybook = `- name: Configure the app
  hosts: rec
  become: true
  tasks:
    - name: Deploy app config
      ansible.builtin.copy:
        dest: "{{ conf_dir }}/app.conf"
        content: "two\n"
        mode: "0644"
    - name: Set accept_redirects at boot
      ansible.builtin.copy:
        dest: ` + recordSysctlFile + `
        content: "` + recordSysctlKey + ` = 1\n"
        mode: "0644"
    - name: Apply accept_redirects now
      ansible.builtin.command: sysctl -w ` + recordSysctlKey + `=1
      changed_when: false
    - name: Not run here
      ansible.builtin.copy:
        dest: "{{ conf_dir }}/never.conf"
        content: "never\n"
      when: false
- name: Second play
  hosts: all
  gather_facts: false
  tasks:
    - name: Write one file per host
      ansible.builtin.copy:
        dest: "{{ conf_dir }}/{{ item }}.conf"
        content: "{{ item }}\n"
        mode: "0644"
      loop: [first, second]
      become: true
      when: inventory_hostname == 'rec'
    - name: Something on the controller
      ansible.builtin.copy:
        dest: "{{ playbook_dir }}/controller.txt"
        content: "local\n"
      when: inventory_hostname == 'controller'
`

const recordFailPlaybook = `- name: A run that fails
  hosts: rec
  become: true
  tasks:
    - name: Change the app config
      ansible.builtin.copy:
        dest: "{{ conf_dir }}/app.conf"
        content: "three\n"
        mode: "0644"
    - name: Fail
      ansible.builtin.fail:
        msg: on purpose
`

// TestAnsibleRecord runs playbooks that record themselves, with nothing
// done beforehand but lemano init: the host's target is made from the
// inventory, its host key checked against the user's known_hosts; a
// host whose key differs there is refused and named; --limit keeps a host
// out; per-task attribution; the line at the end of the run; a check-mode
// run takes no pass; a run that changes nothing is in history and the
// summary; a failed run leaves the baseline; a missing lemano is a
// warning, with the plugin as a single file.
func TestAnsibleRecord(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	other := pickHost(t, true, "debian-12")
	leases(t, []string{other.name}, []string{hostRevertRocky})
	h := lab.host(t, hostRevertRocky, nil)

	was := strings.TrimSpace(h.root("sysctl -n " + recordSysctlKey))
	h.cleanup("rm -rf " + recordDir + " " + recordSysctlFile + " && sysctl -w " + recordSysctlKey + "=" + was + " >/dev/null")
	h.root(fmt.Sprintf(`rm -rf %[1]s && mkdir -p %[1]s && printf 'one\n' >%[1]s/app.conf
mkdir -p /etc/sysctl.d && printf '%[2]s = 0\n' >%[3]s && sysctl -w %[2]s=0 >/dev/null`, recordDir, recordSysctlKey, recordSysctlFile))

	e := newEnv(t)
	e.initStore()
	key := credentialPath(t, h.target.Credential)

	// The user's own known_hosts: the right key for rec, a wrong one for
	// the other host.
	scan, err := exec.CommandContext(t.Context(), "ssh-keyscan", "-t", "ed25519", h.target.Host).Output() //nolint:gosec // the lab host the test leases
	if err != nil || len(scan) == 0 {
		t.Fatalf("ssh-keyscan %s: %v", h.target.Host, err)
	}
	wrong := filepath.Join(t.TempDir(), "wrong")
	if out, err := exec.CommandContext(t.Context(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", wrong).CombinedOutput(); err != nil { //nolint:gosec // a key file of the test's own
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub := readFile(t, wrong+".pub")
	known := string(scan) + other.conn.Host + " " + strings.Join(strings.Fields(pub)[:2], " ") + "\n"
	userKnown := filepath.Join(e.sshDir(), "known_hosts")
	if err := os.WriteFile(userKnown, []byte(known), 0o600); err != nil {
		t.Fatal(err)
	}
	// ssh expands ~ with the account's home, not HOME: the test's ssh
	// configuration names its own file.
	if err := os.WriteFile(e.sshConfigPath(), []byte("Host *\n  UserKnownHostsFile "+userKnown+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	w := newRecordWorld(t, e, fmt.Sprintf(`all:
  vars:
    conf_dir: %[3]s
    ansible_user: lemano
    ansible_ssh_private_key_file: %[2]s
  hosts:
    rec:
      ansible_host: %[1]s
    wrongkey:
      ansible_host: %[4]s
    elsewhere:
      ansible_host: 192.0.2.10
    controller:
      ansible_connection: local
      ansible_python_interpreter: "{{ ansible_playbook_python }}"
`, h.target.Host, key, recordDir, other.conn.Host))
	w.write("site.yml", recordPlaybook)
	w.write("fail.yml", recordFailPlaybook)

	// The first run: no target yet, and --limit leaves one host out.
	out := w.run(nil, 0, "ansible-playbook", "--limit", "rec,wrongkey,controller", "site.yml")
	t.Logf("ansible-playbook --limit rec,wrongkey,controller site.yml:\n%s", out)
	if !regexp.MustCompile(`lemano: recorded rec \(generation 1: 2 added, 3 changed; new target; baseline moved\)`).MatchString(out) {
		t.Errorf("no line saying what was recorded:\n%s", out)
	}
	notRecorded := regexp.MustCompile(`(?m)^lemano: not recorded: .*$`).FindString(out)
	if !strings.Contains(notRecorded, "controller (not an SSH host") || !strings.Contains(notRecorded, "wrongkey (host key") ||
		strings.Contains(out, "elsewhere") {
		t.Errorf("not-recorded line %q; elsewhere must not be named:\n%s", notRecorded, out)
	}
	if !strings.Contains(out, "[WARNING]: lemano: wrongkey not recorded: host key") {
		t.Errorf("no warning for the refused host key:\n%s", out)
	}
	names := map[string]bool{}
	for _, tg := range decode[targetList](t, e.expect(0, "get", "targets", "-o", "json")).Items {
		names[tg.Metadata.Name] = true
	}
	if !names["rec"] || names["elsewhere"] || names["controller"] {
		t.Errorf("targets = %v, want rec made from the inventory, and no target for elsewhere or controller", names)
	}

	gens := recordHistory(e, "rec")
	if len(gens) != 2 || gens[1].Trigger != v1alpha1.TriggerRun || gens[1].Run == nil {
		t.Fatalf("generations = %+v, want the first discovery and the pass after the run", gens)
	}
	if r := gens[1].Run; r.Tool != "ansible" || r.Title != "site.yml" || r.Unit != "task" || r.Meta["plays"] != "Configure the app, Second play" {
		t.Errorf("the run = %+v", r)
	}
	if !regexp.MustCompile(`^ansible run site.yml by \S+: 2 added, 3 changed; all 5 by the run, 4 matched to the task that made them$`).MatchString(gens[1].Summary) {
		t.Errorf("summary = %q", gens[1].Summary)
	}
	runDiff := decode[v1alpha1.Diff](t, e.expect(0, "diff", "rec", "0", "1", "-o", "json"))
	for id, notes := range map[string][]string{
		"File/" + recordDir + "/app.conf":    {"Deploy app config"},
		"File/" + recordDir + "/first.conf":  {"Write one file per host"},
		"File/" + recordDir + "/second.conf": {"Write one file per host"},
		"File/" + recordSysctlFile:           {"Set accept_redirects at boot"},
	} {
		if a := attributionOf(runDiff, id); a == nil || a.Confidence != v1alpha1.ConfidenceRun || a.Run == nil || !slices.Equal(a.Run.Notes, notes) {
			t.Errorf("%s: attribution %+v, want the run with notes %q", id, a, notes)
		}
	}
	if attributionOf(runDiff, "File/"+recordDir+"/never.conf") != nil {
		t.Error("a skipped task's file is in the diff")
	}
	if got := baselineSeq(e, "rec"); got != 1 {
		t.Errorf("baseline %d, want 1: the successful run moves it", got)
	}

	// Check mode takes no pass.
	passes := func() int {
		return len(decode[v1alpha1.History](t, e.expect(0, "history", "rec", "--passes", "-o", "json")).Passes)
	}
	taken := passes()
	w.run(nil, 0, "ansible-playbook", "--check", "--limit", "rec", "site.yml")
	if got := passes(); got != taken {
		t.Errorf("--check took %d passes", got-taken)
	}

	// A hand change, then a run that changes nothing: the change is drift
	// found before the run; the run is in history with no generation.
	h.root("printf 'by hand\\n' >" + recordDir + "/hand.conf")
	out = w.run(nil, 0, "ansible-playbook", "--limit", "rec", "site.yml")
	if !strings.Contains(out, "lemano: recorded rec (nothing changed; baseline moved)") {
		t.Errorf("no line for a run that changed nothing:\n%s", out)
	}
	hist := decode[v1alpha1.History](t, e.expect(0, "history", "rec", "-o", "json"))
	if len(hist.Generations) != 3 || hist.Generations[2].Trigger != "discover" {
		t.Fatalf("generations = %+v, want the hand change as drift", hist.Generations)
	}
	if a := attributionOf(decode[v1alpha1.Diff](t, e.expect(0, "diff", "rec", "1", "2", "-o", "json")), "File/"+recordDir+"/hand.conf"); a == nil || a.Confidence == v1alpha1.ConfidenceRun {
		t.Errorf("the hand change: %+v", a)
	}
	if n := len(hist.Runs); n != 2 || hist.Runs[1].Generation != nil || hist.Runs[1].Result != v1alpha1.PassUnchanged ||
		!strings.HasSuffix(hist.Runs[1].Summary, ": nothing changed") || hist.Runs[1].PassID == "" {
		t.Errorf("runs = %+v", hist.Runs)
	}
	text := e.expect(0, "history", "rec").Stdout
	if !regexp.MustCompile(`(?m)^-\s+\S+\s+run\s+unchanged\s+ansible run site.yml by \S+: nothing changed$`).MatchString(text) {
		t.Errorf("history lacks the run that changed nothing:\n%s", text)
	}
	if got := baselineSeq(e, "rec"); got != 2 {
		t.Errorf("baseline %d, want 2", got)
	}
	summary := e.expect(0, "summary").Stdout
	if !strings.Contains(summary, ": nothing changed") {
		t.Errorf("summary lacks the run that changed nothing:\n%s", summary)
	}
	t.Logf("lemano history rec:\n%s", text)
	t.Logf("lemano diff rec 0 1:\n%s", e.expect(0, "diff", "rec", "0", "1").Stdout)
	t.Logf("lemano summary:\n%s", summary)

	// A failed run is recorded, and leaves the baseline where it was.
	out = w.run(nil, 2, "ansible-playbook", "fail.yml")
	gens = recordHistory(e, "rec")
	if len(gens) != 4 || gens[3].Trigger != v1alpha1.TriggerRun || gens[3].Run.Title != "fail.yml" {
		t.Fatalf("after a failed run: %+v\n%s", gens, out)
	}
	if got := baselineSeq(e, "rec"); got != 2 {
		t.Errorf("baseline %d after a failed run, want 2", got)
	}

	// The plugin as a single file, with lemano missing: a warning, and
	// the play succeeds.
	w.config("record", true)
	out = w.run([]string{"LEMANO_ANSIBLE_LEMANO=/nonexistent/lemano"}, 0, "ansible-playbook", "--limit", "rec", "site.yml")
	if !strings.Contains(out, "lemano: this run is not recorded: /nonexistent/lemano not found") ||
		!strings.Contains(out, "lemano: not recorded: /nonexistent/lemano not found") {
		t.Errorf("no warning that lemano is missing:\n%s", out)
	}
	if n := len(recordHistory(e, "rec")); n != 4 {
		t.Errorf("a run without lemano wrote %d generations", n-4)
	}
}

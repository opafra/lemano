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
	"slices"
	"strconv"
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
      changed_when: true
    - name: Not run here
      ansible.builtin.copy:
        dest: "{{ conf_dir }}/never.conf"
        content: "never\n"
      when: false
- name: Second play
  hosts: all
  become: "{{ inventory_hostname == 'rec' }}"
  tasks:
    - name: Write one file per host
      ansible.builtin.copy:
        dest: "{{ conf_dir }}/{{ item }}.conf"
        content: "{{ item }}\n"
        mode: "0644"
      loop: [first, second]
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

const recordSinglePlaybook = `- name: Single file plugin
  hosts: rec
  become: true
  tasks:
    - name: Change the app config again
      ansible.builtin.copy:
        dest: "{{ conf_dir }}/app.conf"
        content: "four\n"
        mode: "0644"
`

// TestAnsibleRecord runs playbooks that record themselves: the run's
// before and after generations, per-task attribution, a hand change made
// before the run, the baseline, a check-mode run, a failed run, a host
// with no target, lemano missing, and the plugin as a single file.
func TestAnsibleRecord(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky)
	h := lab.host(t, hostRevertRocky, nil)

	was := strings.TrimSpace(h.root("sysctl -n " + recordSysctlKey))
	h.cleanup("rm -rf " + recordDir + " " + recordSysctlFile + " && sysctl -w " + recordSysctlKey + "=" + was + " >/dev/null")
	h.root(fmt.Sprintf(`rm -rf %[1]s && mkdir -p %[1]s && printf 'one\n' >%[1]s/app.conf
mkdir -p /etc/sysctl.d && printf '%[2]s = 0\n' >%[3]s && sysctl -w %[2]s=0 >/dev/null`, recordDir, recordSysctlKey, recordSysctlFile))

	e := newEnv(t)
	e.initStore()
	e.writeTarget(targetSpec{name: "rec", host: h.target.Host, port: 22, user: "lemano", credential: h.target.Credential})
	first := e.discover(0, "rec", "--accept-new-host-key")
	if first.Generation == nil {
		t.Fatal("no first generation")
	}
	// The plugin reads the store's copy of the target: no target file.
	if err := os.Remove(filepath.Join(e.targetsDir, "rec.yaml")); err != nil {
		t.Fatal(err)
	}

	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf(`all:
  vars:
    conf_dir: %[3]s
  hosts:
    rec:
      ansible_host: %[1]s
      ansible_user: lemano
      ansible_ssh_private_key_file: %[2]s
    controller:
      ansible_connection: local
      ansible_python_interpreter: "{{ ansible_playbook_python }}"
`, h.target.Host, key, recordDir))
	w.write("site.yml", recordPlaybook)
	w.write("fail.yml", recordFailPlaybook)
	w.write("single.yml", recordSinglePlaybook)

	// A hand change before the run: drift the run's pass before finds.
	h.root("printf 'by hand\\n' >" + recordDir + "/hand.conf")

	out := w.run(nil, 0, "ansible-playbook", "site.yml")
	t.Logf("ansible-playbook site.yml:\n%s", out)
	if n := strings.Count(out, "lemano: no target for controller"); n != 1 {
		t.Errorf("the host with no target is named %d times, want once:\n%s", n, out)
	}
	if strings.Contains(out, "[WARNING]: lemano") && !strings.Contains(out, "no target for controller") {
		t.Errorf("lemano warned:\n%s", out)
	}

	gens := recordHistory(e, "rec")
	if len(gens) != 3 {
		t.Fatalf("generations = %+v, want the first discovery, the pass before the run (the hand change) and the pass after it", gens)
	}
	before, after := gens[1], gens[2]
	if before.Trigger != "discover" || after.Trigger != v1alpha1.TriggerRun || after.Run == nil {
		t.Fatalf("triggers %q and %q (run %+v), want discover then run", before.Trigger, after.Trigger, after.Run)
	}
	if r := after.Run; r.Tool != "ansible" || r.Title != "site.yml" || r.Meta["plays"] != "Configure the app, Second play" ||
		!strings.HasSuffix(r.Meta["playbook"], "site.yml") || r.Meta["user"] == "" {
		t.Errorf("the run = %+v", r)
	}
	if !strings.HasPrefix(after.Summary, "ansible run site.yml by ") {
		t.Errorf("summary = %q", after.Summary)
	}

	// The hand change is drift found before the run, never the run's.
	drift := decode[v1alpha1.Diff](t, e.expect(0, "diff", "rec", "0", "1", "-o", "json"))
	if a := attributionOf(drift, "File/"+recordDir+"/hand.conf"); a == nil || a.Confidence == v1alpha1.ConfidenceRun {
		t.Errorf("the hand change: %+v", a)
	}
	runDiff := decode[v1alpha1.Diff](t, e.expect(0, "diff", "rec", "1", "2", "-o", "json"))
	if attributionOf(runDiff, "File/"+recordDir+"/hand.conf") != nil {
		t.Error("the hand change is in the run's diff")
	}
	for id, notes := range map[string][]string{
		"File/" + recordDir + "/app.conf":    {"Deploy app config"},
		"File/" + recordDir + "/first.conf":  {"Write one file per host"},
		"File/" + recordDir + "/second.conf": {"Write one file per host"},
		"File/" + recordSysctlFile:           {"Set accept_redirects at boot"},
		"Sysctl/" + recordSysctlKey:          nil,
	} {
		a := attributionOf(runDiff, id)
		if a == nil || a.Confidence != v1alpha1.ConfidenceRun || a.Run == nil || a.Run.Tool != "ansible" ||
			!slices.Equal(a.Run.Notes, notes) {
			t.Errorf("%s: attribution %+v, want the run with notes %q", id, a, notes)
			continue
		}
	}
	if attributionOf(runDiff, "File/"+recordDir+"/never.conf") != nil {
		t.Error("a skipped task's file is in the diff")
	}
	if got := baselineSeq(e, "rec"); got != 2 {
		t.Errorf("baseline %d, want 2: the successful run moves it", got)
	}
	t.Logf("lemano history rec:\n%s", e.expect(0, "history", "rec").Stdout)
	t.Logf("lemano diff rec 1 2:\n%s", e.expect(0, "diff", "rec", "1", "2").Stdout)
	t.Logf("lemano summary:\n%s", e.expect(0, "summary").Stdout)

	// Check mode records nothing: not even a pass that finds nothing
	// changed.
	passes := func() int {
		return len(decode[v1alpha1.History](t, e.expect(0, "history", "rec", "--passes", "-o", "json")).Passes)
	}
	taken := passes()
	w.run(nil, 0, "ansible-playbook", "--check", "site.yml")
	if got := passes(); got != taken {
		t.Errorf("--check took %d passes", got-taken)
	}

	// A failed run is recorded, and leaves the baseline where it was.
	out = w.run(nil, 2, "ansible-playbook", "fail.yml")
	gens = recordHistory(e, "rec")
	if len(gens) != 4 || gens[3].Trigger != v1alpha1.TriggerRun || gens[3].Run.Title != "fail.yml" {
		t.Fatalf("after a failed run: %+v\n%s", gens, out)
	}
	failDiff := decode[v1alpha1.Diff](t, e.expect(0, "diff", "rec", "2", "3", "-o", "json"))
	if a := attributionOf(failDiff, "File/"+recordDir+"/app.conf"); a == nil || a.Run == nil || !slices.Equal(a.Run.Notes, []string{"Change the app config"}) {
		t.Errorf("the failed run's change: %+v", a)
	}
	if got := baselineSeq(e, "rec"); got != 2 {
		t.Errorf("baseline %d after a failed run, want 2", got)
	}

	// lemano missing: a warning, and the play succeeds.
	out = w.run([]string{"LEMANO_ANSIBLE_LEMANO=/nonexistent/lemano"}, 0, "ansible-playbook", "single.yml")
	if !strings.Contains(out, "/nonexistent/lemano not found") {
		t.Errorf("no warning that lemano is missing:\n%s", out)
	}
	if n := len(recordHistory(e, "rec")); n != 4 {
		t.Errorf("a run without lemano wrote %d generations", n-4)
	}

	// The plugin as a single file in callback_plugins/.
	w.config("record", true)
	h.root("printf 'one\\n' >" + recordDir + "/app.conf")
	w.run(nil, 0, "ansible-playbook", "single.yml")
	gens = recordHistory(e, "rec")
	last := gens[len(gens)-1]
	if last.Trigger != v1alpha1.TriggerRun || last.Run.Title != "single.yml" {
		t.Fatalf("the single-file plugin recorded %+v", gens)
	}
	d := decode[v1alpha1.Diff](t, e.expect(0, "diff", "rec", strconv.FormatInt(last.Seq-1, 10), strconv.FormatInt(last.Seq, 10), "-o", "json"))
	if a := attributionOf(d, "File/"+recordDir+"/app.conf"); a == nil || a.Run == nil || !slices.Equal(a.Run.Notes, []string{"Change the app config again"}) {
		t.Errorf("single-file plugin: %+v", a)
	}
	if got := baselineSeq(e, "rec"); got != last.Seq {
		t.Errorf("baseline %d, want %d", got, last.Seq)
	}
}

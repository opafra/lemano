// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// recordTwoHosts is a recorded-run world over the two Ansible-ready lab
// hosts: "rec" (revert-rocky) and "other" (revert-fresh), each with
// delegateDir made and put back at the end.
const delegateDir = "/etc/lemano-e2e-delegate"

func recordTwoHosts(t *testing.T) (*env, *recordWorld, *revertHost, *revertHost) {
	t.Helper()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky, hostRevertFresh)
	a := lab.host(t, hostRevertRocky, nil)
	b := lab.host(t, hostRevertFresh, nil)
	for _, h := range []*revertHost{a, b} {
		h.cleanup("rm -rf " + delegateDir)
		h.root("rm -rf " + delegateDir + " && mkdir -p " + delegateDir + " && printf 'one\\n' >" + delegateDir + "/app.conf")
	}
	e := newEnv(t)
	w := newRecordWorld(t, e, fmt.Sprintf(`all:
  vars:
    ansible_user: lemano
    ansible_ssh_private_key_file: %s
  hosts:
    rec:
      ansible_host: %s
    other:
      ansible_host: %s
`, credentialPath(t, a.target.Credential), a.target.Host, b.target.Host))
	return e, w, a, b
}

// A task delegated to another host changes that host, not the play's: the
// run is recorded for the host the play ran on, and the delegated host,
// which is not in the play, is not read, so its change is not claimed by
// the run and is found by the next discovery of that host as drift.
func TestAnsibleRecordDelegatedTask(t *testing.T) {
	t.Parallel()
	e, w, a, b := recordTwoHosts(t)
	w.write("delegate.yml", `- name: A play on one host with a delegated task
  hosts: rec
  become: true
  gather_facts: false
  tasks:
    - name: Change the play host
      ansible.builtin.copy:
        dest: `+delegateDir+`/mine.conf
        content: "mine\n"
        mode: "0644"
    - name: Change the other host
      ansible.builtin.copy:
        dest: `+delegateDir+`/delegated.conf
        content: "delegated\n"
        mode: "0644"
      delegate_to: other
`)
	out := w.run(nil, 0, "ansible-playbook", "delegate.yml")
	t.Logf("a play with a delegated task:\n%s", out)
	if got := strings.TrimSpace(b.root("cat " + delegateDir + "/delegated.conf")); got != "delegated" {
		t.Fatalf("the delegated task did not change the other host: %q", got)
	}
	if got := strings.TrimSpace(a.root("ls " + delegateDir)); strings.Contains(got, "delegated") {
		t.Fatalf("the delegated file is on the play host: %q", got)
	}

	names := map[string]bool{}
	for _, tg := range decode[targetList](t, e.expect(0, "target", "list", "-o", "json")).Items {
		names[tg.Metadata.Name] = true
	}
	t.Logf("targets after the run: %v", names)
	if !names["rec"] {
		t.Fatalf("targets = %v, want the play's host", names)
	}
	if names["other"] {
		t.Errorf("targets = %v: the delegated host is not in the play and must not be read as part of it", names)
	}

	// The play host's history claims its own change and not the delegated one.
	gens := recordHistory(e, "rec")
	last := gens[len(gens)-1]
	if last.Trigger != v1alpha1.TriggerRun || last.Run == nil {
		t.Fatalf("generations of rec = %+v, want a run at the end", gens)
	}
	d := decode[v1alpha1.Diff](t, e.expect(0, "diff", "rec", "0", fmt.Sprint(last.Seq), "-o", "json"))
	if a := attributionOf(d, "File/"+delegateDir+"/mine.conf"); a == nil || a.Confidence != v1alpha1.ConfidenceRun ||
		a.Run == nil || len(a.Run.Notes) != 1 || a.Run.Notes[0] != "Change the play host" {
		t.Errorf("the play host's own change: attribution %+v", a)
	}
	for _, id := range append(append(d.Objects.Added, d.Objects.Changed...), d.Objects.Removed...) {
		if strings.Contains(id, "delegated.conf") {
			t.Errorf("rec's history holds the delegated host's file: %s", id)
		}
	}
	for _, at := range d.Attribution {
		if at.Run != nil {
			for _, n := range at.Run.Notes {
				if n == "Change the other host" {
					t.Errorf("rec's history attributes the delegated task: %+v", at)
				}
			}
		}
	}
	if strings.Contains(out, "lemano: recorded other") {
		t.Errorf("the run line records the delegated host:\n%s", out)
	}

	// The next read of the delegated host finds its change as drift: it is
	// nobody's run.
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", filepath.Join(w.dir, "hosts.yml"), "other")
	hist := recordHistory(e, "other")
	t.Logf("generations of other: %+v", hist)
	for _, g := range hist {
		if g.Trigger == v1alpha1.TriggerRun {
			t.Errorf("a run generation on the delegated host: %+v", g)
		}
	}

	// Now the delegated host has a target of its own, read before the run:
	// the same play changes it again, and the run is recorded for it too.
	// What the play host's history claims stays its own.
	w.write("delegate2.yml", `- name: A second play with a delegated task
  hosts: rec
  become: true
  gather_facts: false
  tasks:
    - name: Change the other host again
      ansible.builtin.copy:
        dest: `+delegateDir+`/delegated2.conf
        content: "delegated again\n"
        mode: "0644"
      delegate_to: other
`)
	out2 := w.run(nil, 0, "ansible-playbook", "delegate2.yml")
	t.Logf("a second play with a delegated task:\n%s", out2)
	// The product reads only the hosts the play runs on: the delegated
	// host is named as not recorded, with the cause, and the play host's
	// run found nothing changed on it.
	if !strings.Contains(out2, "lemano: recorded rec (nothing changed)") ||
		!strings.Contains(out2, "lemano: not recorded: other (no pass before the run (added during the run))") {
		t.Errorf("the end lines of a run that changed only a delegated host:\n%s", out2)
	}
	for _, g := range recordHistory(e, "other") {
		if g.Trigger == v1alpha1.TriggerRun {
			t.Errorf("a run generation on the delegated host: %+v", g)
		}
	}
}

// A play stopped by any_errors_fatal: both hosts' passes after the run are
// recorded, the run is a failed one, the baseline stays where the last
// good run left it, and the end line says the run failed.
func TestAnsibleRecordFatalError(t *testing.T) {
	t.Parallel()
	e, w, a, b := recordTwoHosts(t)
	w.write("good.yml", `- name: A good run
  hosts: all
  become: true
  gather_facts: false
  tasks:
    - name: Write the good file
      ansible.builtin.copy:
        dest: `+delegateDir+`/good.conf
        content: "good\n"
        mode: "0644"
`)
	w.write("fatal.yml", `- name: A play that stops on an error
  hosts: all
  become: true
  gather_facts: false
  any_errors_fatal: true
  tasks:
    - name: Change before the failure
      ansible.builtin.copy:
        dest: `+delegateDir+`/before.conf
        content: "before\n"
        mode: "0644"
    - name: Fail on one host
      ansible.builtin.fail:
        msg: on purpose
      when: inventory_hostname == 'other'
    - name: Never reached
      ansible.builtin.copy:
        dest: `+delegateDir+`/after.conf
        content: "after\n"
        mode: "0644"
`)
	good := w.run(nil, 0, "ansible-playbook", "good.yml")
	t.Logf("the good run:\n%s", good)
	base := map[string]int64{"rec": baselineSeq(e, "rec"), "other": baselineSeq(e, "other")}
	if base["rec"] < 0 || base["other"] < 0 {
		t.Fatalf("the good run left baselines %v", base)
	}
	before := map[string]int{"rec": len(recordHistory(e, "rec")), "other": len(recordHistory(e, "other"))}

	out := w.run(nil, 2, "ansible-playbook", "fatal.yml")
	t.Logf("the run stopped by an error:\n%s", out)
	for _, h := range []*revertHost{a, b} {
		if got := strings.TrimSpace(h.root("ls " + delegateDir)); !strings.Contains(got, "before.conf") || strings.Contains(got, "after.conf") {
			t.Errorf("%s holds %q: the first task should have run and the last not", h.name, got)
		}
	}
	for _, name := range []string{"rec", "other"} {
		gens := recordHistory(e, name)
		if len(gens) != before[name]+1 {
			t.Errorf("%s: %d generations, want %d: the pass after the failed run is recorded", name, len(gens), before[name]+1)
			continue
		}
		last := gens[len(gens)-1]
		if last.Trigger != v1alpha1.TriggerRun || last.Run == nil || last.Run.Title != "fatal.yml" {
			t.Errorf("%s: last generation %+v, want the failed run", name, last)
			continue
		}
		t.Logf("%s: run meta %v, summary %q", name, last.Run.Meta, last.Summary)
		if last.Run.Outcome != v1alpha1.RunOutcomeFailed {
			t.Errorf("%s: the run's outcome is %q, want failed (history -o json)", name, last.Run.Outcome)
		}
		if !strings.Contains(last.Summary, "(failed on the host)") {
			t.Errorf("%s: the history summary %q does not say the run failed", name, last.Summary)
		}
		if got := baselineSeq(e, name); got != base[name] {
			t.Errorf("%s: baseline %d after the failed run, want %d", name, got, base[name])
		}
		d := decode[v1alpha1.Diff](t, e.expect(0, "diff", name, fmt.Sprint(last.Seq-1), fmt.Sprint(last.Seq), "-o", "json"))
		if !contains(d.Objects.Added, "File/"+delegateDir+"/before.conf") {
			t.Errorf("%s: the change before the failure is not in the run's generation: %+v", name, d.Objects)
		}
	}
	for _, name := range []string{"rec", "other"} {
		if !strings.Contains(out, "lemano: recorded") || !strings.Contains(out, name+" (") {
			t.Errorf("the end line does not name %s:\n%s", name, out)
		}
	}
	for _, name := range []string{"rec", "other"} {
		if !strings.Contains(out, name+" (generation") || strings.Count(out, "run failed, baseline not moved") < 2 {
			t.Errorf("the end line does not say the run failed on %s and its baseline stayed:\n%s", name, out)
		}
	}
	// The end line says the baselines stayed: the run did not succeed.
	if strings.Contains(out, "baseline moved") {
		t.Errorf("the end line says a baseline moved after a failed run:\n%s", out)
	}
	t.Logf("history of other:\n%s", e.expect(0, "history", "other").Stdout)

	// A run that fails and changes nothing writes no generation, and the
	// failure is still in history, as a run of its own, in the text and in
	// the JSON.
	w.write("nochange.yml", `- name: A play that fails and changes nothing
  hosts: all
  become: true
  gather_facts: false
  any_errors_fatal: true
  tasks:
    - name: Fail on one host
      ansible.builtin.fail:
        msg: on purpose
      when: inventory_hostname == 'other'
`)
	gensBefore := map[string]int{"rec": len(recordHistory(e, "rec")), "other": len(recordHistory(e, "other"))}
	t.Logf("the failed run that changes nothing:\n%s", w.run(nil, 2, "ansible-playbook", "nochange.yml"))
	for _, name := range []string{"rec", "other"} {
		h := decode[v1alpha1.History](t, e.expect(0, "history", name, "-o", "json"))
		if len(h.Generations) != gensBefore[name] {
			t.Errorf("%s: %d generations after a run that changed nothing, want %d", name, len(h.Generations), gensBefore[name])
		}
		var last *v1alpha1.RunPass
		for i := range h.Runs {
			if h.Runs[i].Title == "nochange.yml" {
				last = &h.Runs[i]
			}
		}
		if last == nil || last.Generation != nil || last.Outcome != v1alpha1.RunOutcomeFailed ||
			!strings.Contains(last.Summary, "(failed on the host)") {
			t.Errorf("%s: runs = %+v, want nochange.yml with outcome failed and no generation", name, h.Runs)
		}
		text := e.expect(0, "history", name).Stdout
		if !strings.Contains(text, "(failed on the host): nothing changed") {
			t.Errorf("%s: history does not show the failed run:\n%s", name, text)
		}
		sum := decode[v1alpha1.Summary](t, e.expect(0, "summary", "--since", "1h", "-o", "json"))
		found := false
		for _, ts := range sum.Targets {
			if ts.Name != name {
				continue
			}
			for _, r := range ts.Runs {
				found = found || (r.Title == "nochange.yml" && r.Outcome == v1alpha1.RunOutcomeFailed)
			}
			if ts.State != v1alpha1.SummaryAttention {
				t.Errorf("%s: summary state %q, want attention after a failed run", name, ts.State)
			}
		}
		if !found {
			t.Errorf("%s: the summary does not carry the failed run: %+v", name, sum.Targets)
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

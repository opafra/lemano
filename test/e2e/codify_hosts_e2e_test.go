// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// TestAnsibleCodifyTwoHosts applies the role project to two hosts and
// changes a variable's value by hand on one of them: codify sets it in
// that host's host_vars, leaves the role's default alone, and both hosts
// then check in sync.
func TestAnsibleCodifyTwoHosts(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH to apply the patch")
	}
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky, hostRevertFresh)
	one := lab.host(t, hostRevertRocky, nil)
	two := lab.host(t, hostRevertFresh, nil)
	for _, h := range []*revertHost{one, two} {
		h.cleanup("rm -rf " + codifyDir)
		h.root("rm -rf " + codifyDir)
	}

	e := newEnv(t)
	key := credentialPath(t, one.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n"+
		"  hosts:\n    one:\n      ansible_host: %s\n    two:\n      ansible_host: %s\n", key, one.target.Host, two.target.Host))
	copyProjectTree(t, filepath.Join(repoRoot, "test", "e2e", "testdata", "codify"), w.dir)
	galaxy := filepath.Join(filepath.Dir(w.dir), "galaxy-roles")
	copyProjectTree(t, filepath.Join(repoRoot, "test", "e2e", "testdata", "codify-galaxy"), galaxy)
	w.write("ansible.cfg", fmt.Sprintf("[defaults]\ninventory = hosts.yml\nhost_key_checking = False\ncallbacks_enabled = lemano.lemano.record\n"+
		"collections_path = %s:/usr/share/ansible/collections\nroles_path = %s\n", w.collections, galaxy))
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	out := w.run(nil, 0, "ansible-playbook", "site.yml")
	t.Logf("ansible-playbook site.yml:\n%s", out)
	waitBackgroundFullCheck(t, e, "one")
	waitBackgroundFullCheck(t, e, "two")

	two.root(fmt.Sprintf("sed -i 's/^port = 8080$/port = 9090/' %s/app.conf", codifyDir))

	site, inv := filepath.Join(w.dir, "site.yml"), filepath.Join(w.dir, "hosts.yml")
	patchFile := filepath.Join(filepath.Dir(w.dir), "hosts.patch")
	r := e.expect(0, "ansible", "codify", site, "-i", inv, "--only", "File/"+codifyDir+"/app.conf", "--out", patchFile)
	t.Logf("lemano ansible codify:\n%s", r.Stdout)
	if !strings.Contains(r.Stdout, "edit: host_vars/two.yml app_port (the value differs on these hosts only)") {
		t.Errorf("the value is not set for the one host that differs")
	}
	// Checked alone with --limit, two still gets the value in its
	// host_vars, and the preview names the host left alone.
	limited := e.expect(0, "ansible", "codify", site, "-i", inv, "--limit", "two", "--no-refresh",
		"--only", "File/"+codifyDir+"/app.conf")
	t.Logf("lemano ansible codify --limit two:\n%s", limited.Stdout)
	if !strings.Contains(limited.Stdout, "edit: host_vars/two.yml app_port (also used by one: not changed there)") {
		t.Errorf("the limited run does not protect the host outside the check")
	}
	patch := readFile(t, patchFile)
	t.Logf("the patch:\n%s", patch)
	if strings.Contains(patch, "roles/app/defaults/main.yml") || !strings.Contains(patch, "+++ b/host_vars/two.yml") ||
		!strings.Contains(patch, "+app_port: 9090\n") {
		t.Errorf("the patch does not set app_port in host_vars/two.yml alone")
	}
	apply := exec.CommandContext(t.Context(), "git", "apply", patchFile) //nolint:gosec // the test's own patch
	apply.Dir = w.dir
	if b, err := apply.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v\n%s", err, b)
	}

	rc := e.expect(0, "ansible", "check", site, "-i", inv, "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(rc.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, rc.Stdout)
	}
	for _, hc := range report.Hosts {
		for _, o := range hc.Objects {
			if o.ID == "File/"+codifyDir+"/app.conf" && o.State != "inSync" {
				t.Errorf("%s: app.conf is %q after codify, want inSync", hc.Host, o.State)
			}
		}
	}
	if len(report.Hosts) != 2 {
		t.Errorf("hosts compared: %d, not compared: %+v", len(report.Hosts), report.NotRead)
	}
}

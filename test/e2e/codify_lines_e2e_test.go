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

// linesDir is the folder the line-editing role manages on the host.
const linesDir = "/etc/lemano-e2e-lines"

// TestAnsibleCodifyLineEdits applies a role that edits a file line by line
// (a lineinfile task, a blockinfile task, and a lineinfile task that
// removes a line), changes the managed line, the managed block and a line
// the role does not manage by hand, adds the line the role removes, and
// codifies: the task's line and block are set to what the host holds, the
// removing task keeps its line with state present, the unmanaged line is
// never reported, the patch applies, and a check against the edited
// project finds the files in sync.
func TestAnsibleCodifyLineEdits(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky)
	h := lab.host(t, hostRevertRocky, nil)
	h.cleanup("rm -rf " + linesDir)
	h.root("rm -rf " + linesDir)

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n",
		key, h.target.Host))
	copyProjectTree(t, filepath.Join(repoRoot, "test", "e2e", "testdata", "codify-lines"), w.dir)
	w.write("ansible.cfg", fmt.Sprintf("[defaults]\ninventory = hosts.yml\nhost_key_checking = False\ncallbacks_enabled = lemano.lemano.record\n"+
		"collections_path = %s:/usr/share/ansible/collections\n", w.collections))
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")

	out := w.run(nil, 0, "ansible-playbook", "--limit", "rec", "site.yml")
	t.Logf("ansible-playbook site.yml:\n%s", out)
	waitBackgroundFullCheck(t, e, "rec")

	// The hand changes: the managed line, a line in the managed block, a
	// line the role does not manage, and the line the role removes.
	h.root(fmt.Sprintf(`sed -i 's/^port 8080$/port 9090/; s/^timeout = 30$/timeout = 60/' %[1]s/app.conf
printf 'unmanaged = yes\n' >>%[1]s/app.conf
printf 'legacy on\n' >>%[1]s/legacy.conf`, linesDir))

	site, inv := filepath.Join(w.dir, "site.yml"), filepath.Join(w.dir, "hosts.yml")
	patchFile := filepath.Join(filepath.Dir(w.dir), "codify-lines.patch")
	r := e.expect(0, "ansible", "codify", site, "-i", inv, "--limit", "rec", "--out", patchFile)
	t.Logf("lemano ansible codify --out:\n%s", r.Stdout)
	for _, s := range []string{
		"line: port 8080 -> port 9090",
		" line (a literal)",
		" state (a literal)",
		" block (a literal)",
		"line: added, with the line the server holds",
		"wrote " + patchFile,
	} {
		if !strings.Contains(r.Stdout, s) {
			t.Errorf("codify output lacks %q", s)
		}
	}
	if strings.Contains(r.Stdout, "unmanaged") {
		t.Errorf("a line the role does not manage is in the output:\n%s", r.Stdout)
	}
	patch := readFile(t, patchFile)
	t.Logf("the patch:\n%s", patch)
	for _, s := range []string{
		"+    line: port 9090   # the port the app listens on\n",
		"+      timeout = 60\n",
		"-      timeout = 30\n",
		"+    state: present\n",
		"+    line: legacy on\n",
	} {
		if !strings.Contains(patch, s) {
			t.Errorf("the patch lacks %q", s)
		}
	}
	if strings.Contains(patch, "unmanaged") {
		t.Error("the patch carries a line the role does not manage")
	}

	// The patch applies with git apply when there is one; --write edits
	// the project.
	if _, err := exec.LookPath("git"); err == nil {
		original := filepath.Join(filepath.Dir(w.dir), "original-lines")
		copyProjectTree(t, w.dir, original)
		cmd := exec.CommandContext(t.Context(), "git", "apply", patchFile) //nolint:gosec // the test's own command
		cmd.Dir = original
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git apply: %v\n%s", err, b)
		}
	}
	// Only these two: a hidden file also forgotten on the host would become
	// a variable to define, and the check of a play stopped there compares
	// nothing.
	wr := e.expect(0, "ansible", "codify", site, "-i", inv, "--limit", "rec", "--no-refresh", "--write", "--auto-approve",
		"--only", "File/"+linesDir+"/app.conf", "--only", "File/"+linesDir+"/legacy.conf")
	t.Logf("lemano ansible codify --write:\n%s", wr.Stdout)

	// The host against the edited project: both files are in sync.
	rc := e.expect(0, "ansible", "check", site, "-i", inv, "--limit", "rec", "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(rc.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, rc.Stdout)
	}
	states := objectStates(t, report)
	for _, id := range []string{"File/" + linesDir + "/app.conf", "File/" + linesDir + "/legacy.conf"} {
		if states[id] != "inSync" {
			t.Errorf("%s is %q after codify, want inSync", id, states[id])
		}
	}
	// The line the role does not manage is still on the host.
	if got := h.content(linesDir + "/app.conf"); !strings.Contains(got, "unmanaged = yes") {
		t.Errorf("the unmanaged line is gone from app.conf:\n%s", got)
	}
}

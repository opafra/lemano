// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// bulkDir is the hand-made folder of TestForgottenFolderAndEmptyPlay.
const bulkDir = "/etc/lemano-bulk"

// TestForgottenFolderAndEmptyPlay makes, on a revert host, a folder of 300
// small files no package owns and an environment file beside them. The
// check lists the folder as one forgotten entry and the environment file
// on its own, its content never shown; --all-files lists every file. A
// play with no task for the host says so and exits 7. The host is put
// back.
func TestForgottenFolderAndEmptyPlay(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky2)
	h := lab.host(t, hostRevertRocky2, nil)
	h.cleanup("rm -rf " + bulkDir)
	marker := "mk" + randomHex(t, 8)
	h.root(fmt.Sprintf(`rm -rf %[1]s && mkdir -p %[1]s/data && i=0
while [ $i -lt 300 ]; do printf 'row %%s\n' "$i" >%[1]s/data/f$(printf '%%03d' $i); i=$((i+1)); done
printf 'DB_PASSWORD=%[2]s\n' >%[1]s/.env && chmod 0644 %[1]s/.env`, bulkDir, marker))

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n", key, h.target.Host))
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")
	w.write("one.yml", "- hosts: rec\n  gather_facts: false\n  tasks:\n    - name: Read the hostname\n      ansible.builtin.stat:\n        path: /etc/hostname\n")
	w.write("empty.yml", "- hosts: rec\n  gather_facts: false\n  tasks: []\n")

	r := e.expect(0, "ansible", "check", "--accept-new-host-key", filepath.Join(w.dir, "one.yml"), "-i", inv)
	t.Logf("lemano ansible check one.yml:\n%s", r.Stdout)
	if strings.Contains(r.Stdout+r.Stderr, marker) {
		t.Error("the check shows the content of the environment file")
	}
	for _, want := range []string{
		"  forgotten " + bulkDir + "/  300 files, ",
		"  forgotten File/" + bulkDir + "/.env  owned by no package",
	} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("the check lacks %q", want)
		}
	}
	if strings.Contains(r.Stdout, bulkDir+"/data/f000") {
		t.Error("the check lists a file of the folder")
	}

	r = e.expect(0, "ansible", "check", filepath.Join(w.dir, "one.yml"), "-i", inv, "--no-refresh", "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(r.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, r.Stdout)
	}
	found := false
	for _, f := range report.Hosts[0].Folders {
		if f.Path == bulkDir {
			found = f.Files == 300
		}
	}
	if !found {
		t.Errorf("JSON folders = %+v, want %s with 300 files", report.Hosts[0].Folders, bulkDir)
	}
	all := e.expect(0, "ansible", "check", filepath.Join(w.dir, "one.yml"), "-i", inv, "--no-refresh", "--all-files")
	if !strings.Contains(all.Stdout, "File/"+bulkDir+"/data/f299") {
		t.Errorf("--all-files does not list the files:\n%s", all.Stdout)
	}

	empty := e.expect(7, "ansible", "check", filepath.Join(w.dir, "empty.yml"), "-i", inv, "--no-refresh")
	t.Logf("lemano ansible check empty.yml:\n%s", empty.Stdout)
	if !strings.Contains(empty.Stdout, "rec: not compared: no task ran on rec: nothing to compare; add tasks or check with your site playbook") {
		t.Errorf("the empty play does not say so:\n%s", empty.Stdout)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	maskedTestValue = "e2e-masked-value-4f7a19c3"
	maskedTestDir   = "/etc/lemano-e2e-masked"
)

// ansibleCoreMinor returns the minor version of the ansible-core on PATH, as
// 22 for 2.22.0.
func ansibleCoreMinor(t *testing.T) int {
	t.Helper()
	out, err := exec.Command("ansible", "--version").Output()
	if err != nil {
		t.Fatalf("ansible --version: %v", err)
	}
	m := regexp.MustCompile(`core 2\.(\d+)\.`).FindSubmatch(out)
	if m == nil {
		t.Fatalf("no ansible-core version in %q", out)
	}
	var minor int
	if _, err := fmt.Sscanf(string(m[1]), "%d", &minor); err != nil {
		t.Fatal(err)
	}
	return minor
}

// A template task whose content holds a value of a vault-encrypted file. From
// ansible-core 2.22 Ansible replaces that value in the result it gives to
// callbacks, so the content the task would write is not known: the check
// lists the file and does not compare it. Before 2.22 the content is known
// and the file is compared. Either way the value is in no output, no file
// lemano writes and no report: it is neither stored nor printed by lemano.
func TestAnsibleCheckMaskedTemplate(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertFresh)
	h := lab.host(t, hostRevertFresh, nil)
	h.cleanup("rm -rf " + maskedTestDir)
	h.root("rm -rf " + maskedTestDir + " && mkdir -p " + maskedTestDir +
		" && printf 'setting=0\\n' >" + maskedTestDir + "/app.conf && chmod 0644 " + maskedTestDir + "/app.conf")

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n",
		key, h.target.Host))
	w.write("vault-pass", vaultTestPassword+"\n")
	pw := filepath.Join(w.dir, "vault-pass")
	for _, d := range []string{"vars", "templates"} {
		if err := os.MkdirAll(filepath.Join(w.dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w.write("vars/vault.yml", "app_secret: "+maskedTestValue+"\n")
	w.write("templates/app.conf.j2", "setting=1\napi={{ app_secret }}\n")
	w.write("site.yml", `- name: A template with a vaulted value
  hosts: rec
  vars_files: [vars/vault.yml]
  become: true
  tasks:
    - name: Write the configuration
      ansible.builtin.template:
        src: templates/app.conf.j2
        dest: `+maskedTestDir+`/app.conf
        mode: "0644"
`)
	w.run(nil, 0, "ansible-vault", "encrypt", "--vault-password-file", pw, filepath.Join(w.dir, "vars/vault.yml"))

	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "rec")

	res := e.run("ansible", "check", filepath.Join(w.dir, "site.yml"), "-i", inv, "--vault-password-file", pw)
	t.Logf("ansible-core 2.%d, lemano ansible check site.yml (exit %d):\n%s", ansibleCoreMinor(t), res.Code, res.output())
	if res.Code != 0 {
		t.Fatalf("the check failed with exit %d:\n%s", res.Code, res.output())
	}
	s := secrets{"the vaulted value": maskedTestValue, "the vault password": vaultTestPassword}
	if ansibleCoreMinor(t) >= 22 {
		// Ansible hides the value in its own output too, so it is nowhere.
		// The file is listed as drifted, by the task's own result, and its
		// content is said not to be compared.
		if !strings.Contains(res.Stdout, "drifted   File/"+maskedTestDir+"/app.conf") ||
			!strings.Contains(res.Stdout, "the template's rendered content was not given by Ansible, so the file is not compared") {
			t.Errorf("the template's file is not listed as one whose content was not compared:\n%s", res.Stdout)
		}
		e.scanOutput(s)
	} else if !strings.Contains(res.Stdout, "-setting=1") || !strings.Contains(res.Stdout, "+setting=0") {
		// Before 2.22 the content is known and compared. The diff of a
		// world-readable file is shown, and Ansible prints its own: a task
		// that sets `diff: false` is what keeps a value out of both.
		t.Errorf("the template's content was not compared:\n%s", res.Stdout)
	}
	e.scanFiles(s, []string{e.keyPath(), pw}, filepath.Dir(e.home))
}

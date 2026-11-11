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

// The files the secrets codify test changes on its host.
const (
	codifySecretDir = "/etc/lemano-e2e-codify-secrets" //nolint:gosec // G101: a folder, not a credential
	// codifyDropIn changes nothing in sshd: it holds a comment alone, so
	// sshd is never reloaded or restarted.
	codifyDropIn = "/etc/ssh/sshd_config.d/99-lemano-codify.conf"
	// codifySecret is the hand-changed content of a file only root can
	// read: it must never be in plain text in the output or the patch.
	codifySecret = "token = s3cr3t-codify-e2e"
)

// TestAnsibleCodifySecretsAndSshd codifies, on a revert host under an
// exclusive lease, a hand-changed file only root can read with
// --with-secrets, and a forgotten sshd drop-in holding a comment. The
// copied file becomes a Vault-encrypted file in the role, the drop-in
// goes to the role that manages sshd, the patch is applied and the
// playbook run with the Vault password: the host keeps the hand-changed
// content (the copy module decrypts the file) and checks in sync.
func TestAnsibleCodifySecretsAndSshd(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH to apply the patch")
	}
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky2)
	h := lab.host(t, hostRevertRocky2, nil)
	h.cleanup(fmt.Sprintf("rm -rf %s %s", codifySecretDir, codifyDropIn))
	h.root(fmt.Sprintf("rm -rf %s %s", codifySecretDir, codifyDropIn))

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n",
		key, h.target.Host))
	copyProjectTree(t, filepath.Join(repoRoot, "test", "e2e", "testdata", "codify-secrets"), w.dir)
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	w.write("vault-pass", "correct horse battery staple\n")
	pw := filepath.Join(w.dir, "vault-pass")
	out := w.run(nil, 0, "ansible-playbook", "--limit", "rec", "site.yml")
	t.Logf("ansible-playbook site.yml:\n%s", out)
	waitBackgroundFullCheck(t, e, "rec")

	h.root(fmt.Sprintf("printf '%%s\\n' '%s' >%s/token.conf\nprintf '# lemano e2e: a comment, nothing for sshd\\n' >%s && chmod 0644 %s",
		codifySecret, codifySecretDir, codifyDropIn, codifyDropIn))

	site, inv := filepath.Join(w.dir, "site.yml"), filepath.Join(w.dir, "hosts.yml")
	patchFile := filepath.Join(filepath.Dir(w.dir), "secrets.patch")
	r := e.expect(0, "ansible", "codify", site, "-i", inv, "--limit", "rec", "--with-secrets", "--vault-password-file", pw,
		"--only", codifySecretDir+"/token.conf", "--only", codifyDropIn, "--out", patchFile)
	t.Logf("lemano ansible codify --with-secrets:\n%s", r.Stdout)
	for _, s := range []string{
		"roles/vault/files/token.conf (the file the task copies, replaced, encrypted with Ansible Vault)",
		"add to roles/ssh/tasks/main.yml (the role that manages /etc/ssh/sshd_config.d)",
	} {
		if !strings.Contains(r.Stdout, s) {
			t.Errorf("codify output lacks %q", s)
		}
	}
	patch := readFile(t, patchFile)
	t.Logf("the patch:\n%s", patch)
	if strings.Contains(r.Stdout+r.Stderr+patch, "s3cr3t") {
		t.Fatal("the secret is in plain text in the output or the patch")
	}
	if !strings.Contains(patch, "+$ANSIBLE_VAULT;1.1;AES256") {
		t.Error("the copied file is not a Vault file in the patch")
	}
	apply := exec.CommandContext(t.Context(), "git", "apply", patchFile) //nolint:gosec // the test's own patch
	apply.Dir = w.dir
	if b, err := apply.CombinedOutput(); err != nil {
		t.Fatalf("git apply: %v\n%s", err, b)
	}

	// The real run with the password: the copy module decrypts the file.
	applied := w.run(nil, 0, "ansible-playbook", "--limit", "rec", "--vault-password-file", pw, "site.yml")
	t.Logf("ansible-playbook site.yml after the patch:\n%s", applied)
	if got := strings.TrimSpace(h.root("cat " + codifySecretDir + "/token.conf")); got != codifySecret {
		t.Errorf("the host's file holds %d bytes of other content after the run", len(got))
	}
	rc := e.expect(0, "ansible", "check", site, "-i", inv, "--limit", "rec", "--vault-password-file", pw, "-o", "json")
	var report command.CheckReport
	if err := json.Unmarshal([]byte(rc.Stdout), &report); err != nil {
		t.Fatalf("%v:\n%s", err, rc.Stdout)
	}
	states := objectStates(t, report)
	for _, id := range []string{"File/" + codifySecretDir + "/token.conf", "File/" + codifyDropIn} {
		if states[id] != "inSync" {
			t.Errorf("%s is %q after the patch, want inSync", id, states[id])
		}
	}
	// sshd's configuration may hold secrets: the drop-in's content is a
	// Vault value in the ssh role.
	tasks := readFile(t, filepath.Join(w.dir, "roles", "ssh", "tasks", "main.yml"))
	defaults := readFile(t, filepath.Join(w.dir, "roles", "ssh", "defaults", "main.yml"))
	if !strings.Contains(tasks, "dest: "+codifyDropIn) || !strings.Contains(defaults, "!vault |") {
		t.Errorf("the drop-in is not in the ssh role:\n%s\n%s", tasks, defaults)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Test values: the vault password, a vaulted variable and a literal inside
// a vaulted tasks file. None of them may appear in what lemano prints or
// writes.
const (
	vaultTestPassword = "e2e-vault-password-81c4d9" //nolint:gosec // a value made for this test
	vaultTestValue    = "e2e-vaulted-value-6d1f3b9a"
	vaultTestLiteral  = "e2e-vaulted-literal-b52c07"
	vaultTestDir      = "/etc/lemano-e2e-vault"
)

// A playbook may keep its tasks in a vault-encrypted file. With the vault
// password given, the pre-run scan reads the file as Ansible does: a safe
// file is accepted and the check runs; a file holding a task that would
// run for real in check mode is refused, naming the file and the task. A
// vaulted variable's value, the vaulted file's content and the vault
// password appear in no output and in no file lemano writes.
func TestAnsibleCheckVaultedTasks(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertFresh)
	h := lab.host(t, hostRevertFresh, nil)
	h.cleanup("rm -rf " + vaultTestDir)
	h.root("rm -rf " + vaultTestDir + " && mkdir -p " + vaultTestDir +
		" && printf 'old\\n' >" + vaultTestDir + "/app.conf" +
		" && printf 'something else\\n' >" + vaultTestDir + "/secret.conf && chmod 0600 " + vaultTestDir + "/secret.conf")

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  vars:\n    ansible_user: lemano\n    ansible_ssh_private_key_file: %s\n  hosts:\n    rec:\n      ansible_host: %s\n",
		key, h.target.Host))
	// The password file is mode 0600 and goes with the test's folder.
	w.write("vault-pass", vaultTestPassword+"\n")
	pw := filepath.Join(w.dir, "vault-pass")
	files := map[string]string{
		"vars/vault.yml": "app_secret: " + vaultTestValue + "\n",
		"tasks/safe.yml": `- name: Write the plain file
  ansible.builtin.copy:
    dest: ` + vaultTestDir + `/app.conf
    content: "managed\n"
    mode: "0644"
- name: Write the secret file
  # Ansible prints the content of a changed file in a check run with
  # --diff; a task that handles a secret turns that off.
  ansible.builtin.copy:
    dest: ` + vaultTestDir + `/secret.conf
    content: "{{ app_secret }}\n"
    mode: "0600"
  diff: false
`,
		"tasks/unsafe.yml": `- name: Vaulted real task
  ansible.builtin.command: "echo ` + vaultTestLiteral + `"
  check_mode: false
`,
		"safe.yml": `- name: Safe tasks in a vaulted file
  hosts: rec
  vars_files: [vars/vault.yml]
  become: true
  tasks:
    - name: Include the vaulted tasks
      ansible.builtin.include_tasks: tasks/safe.yml
`,
		"unsafe.yml": `- name: A real task in a vaulted file
  hosts: rec
  vars_files: [vars/vault.yml]
  become: true
  tasks:
    - name: Include the vaulted tasks
      ansible.builtin.include_tasks: tasks/unsafe.yml
`,
	}
	for name, body := range files {
		p := filepath.Join(w.dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"vars/vault.yml", "tasks/safe.yml", "tasks/unsafe.yml"} {
		w.run(nil, 0, "ansible-vault", "encrypt", "--vault-password-file", pw, filepath.Join(w.dir, name))
	}
	for _, name := range []string{"vars/vault.yml", "tasks/safe.yml", "tasks/unsafe.yml"} {
		if !strings.HasPrefix(readFile(t, filepath.Join(w.dir, name)), "$ANSIBLE_VAULT;") {
			t.Fatalf("%s is not encrypted", name)
		}
	}

	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "rec")

	// A safe vaulted tasks file: accepted, and the check runs: the plain
	// file is drifted or in sync as the host says, and is compared.
	ok := e.expect(0, "ansible", "check", filepath.Join(w.dir, "safe.yml"), "-i", inv, "--vault-password-file", pw)
	t.Logf("lemano ansible check safe.yml --vault-password-file:\n%s", ok.output())
	if !strings.Contains(ok.Stdout, vaultTestDir+"/app.conf") && !strings.Contains(ok.output(), "drifted") {
		t.Errorf("the check did not compare the vaulted file's tasks:\n%s", ok.output())
	}

	// A vaulted file with a task that runs for real: refused, naming the
	// file and the task.
	refused := e.expect(2, "ansible", "check", filepath.Join(w.dir, "unsafe.yml"), "-i", inv, "--vault-password-file", pw)
	t.Logf("lemano ansible check unsafe.yml --vault-password-file:\n%s", refused.Stderr)
	if !strings.Contains(refused.Stderr, `task "Vaulted real task"`) || !strings.Contains(refused.Stderr, "unsafe.yml") ||
		!strings.Contains(refused.Stderr, "add --allow-unsafe-tasks") {
		t.Errorf("the refusal does not name the file and the task:\n%s", refused.Stderr)
	}

	// Without the password file the playbook cannot be loaded, so it cannot
	// be scanned: the check does not run it.
	for _, f := range []string{"safe.yml", "unsafe.yml"} {
		bare := e.run("ansible", "check", filepath.Join(w.dir, f), "-i", inv)
		if bare.Code == 0 {
			t.Errorf("lemano ansible check %s with no vault password succeeded:\n%s", f, bare.output())
		}
		if !strings.Contains(bare.Stderr, "vault-encrypted and no vault password was given: pass --vault-password-file or --vault-id") {
			t.Errorf("the refusal of %s does not say a vault password is missing:\n%s", f, bare.output())
		}
	}

	s := secrets{"the vaulted variable": vaultTestValue, "a literal of the vaulted file": vaultTestLiteral, "the vault password": vaultTestPassword}
	e.scanOutput(s)
	e.scanFiles(s, []string{e.keyPath(), pw}, filepath.Dir(e.home))
}

// A vaulted group_vars file holds the connection settings of a host: the
// commands that read the inventory decrypt it with the vault options given,
// and fail without them.
func TestAnsibleDiscoverVaultedGroupVars(t *testing.T) {
	t.Parallel()
	requirePlaybook(t)
	lab := newRevertLab(t)
	leaseExclusive(t, hostRevertRocky2)
	h := lab.host(t, hostRevertRocky2, nil)

	e := newEnv(t)
	key := credentialPath(t, h.target.Credential)
	w := newRecordWorld(t, e, fmt.Sprintf("all:\n  hosts:\n    rec:\n      ansible_host: %s\n", h.target.Host))
	w.write("vault-pass", vaultTestPassword+"\n")
	pw := filepath.Join(w.dir, "vault-pass")
	gv := filepath.Join(w.dir, "group_vars", "all.yml")
	if err := os.MkdirAll(filepath.Dir(gv), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gv, []byte("ansible_user: lemano\nansible_ssh_private_key_file: "+key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.run(nil, 0, "ansible-vault", "encrypt", "--vault-password-file", pw, gv)
	if !strings.HasPrefix(readFile(t, gv), "$ANSIBLE_VAULT;") {
		t.Fatal("group_vars/all.yml is not encrypted")
	}
	e.setenv("ANSIBLE_CONFIG", filepath.Join(w.dir, "ansible.cfg"))
	e.setenv("ANSIBLE_NOCOLOR", "1")
	inv := filepath.Join(w.dir, "hosts.yml")

	// The vault password file goes to every command that reads the
	// inventory: ansible-inventory and the evaluation.
	ok := e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "--vault-password-file", pw, "rec")
	t.Logf("lemano ansible discover --vault-password-file:\n%s", ok.output())
	// The same through --vault-id.
	e.expect(0, "ansible", "discover", "--accept-new-host-key", "-i", inv, "--vault-id", "default@"+pw, "rec")
	// The import reads the inventory too.
	imp := e.expect(0, "ansible", "import", "-i", inv, "--vault-password-file", pw)
	if !strings.Contains(imp.Stdout, h.target.Host) {
		t.Errorf("the import did not use the decrypted settings:\n%s", imp.Stdout)
	}

	// Without it no host can be read, and no output holds the password.
	bare := e.run("ansible", "discover", "--accept-new-host-key", "-i", inv, "rec")
	if bare.Code == 0 {
		t.Errorf("lemano ansible discover with no vault password succeeded:\n%s", bare.output())
	}
	s := secrets{"the vault password": vaultTestPassword}
	e.scanOutput(s)
	e.scanFiles(s, []string{e.keyPath(), pw}, filepath.Dir(e.home))
}

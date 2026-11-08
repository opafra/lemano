// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
)

// The login and sudo passwords of a host are vault-encrypted values of the
// inventory, and ansible.cfg names no vault password: the vault options of
// lemano ansible discover reach the Ansible process that reads the
// passwords when lemano connects, not only the ones that read the
// inventory. Without them the command fails and names the vault; with
// --ask-vault-pass the password typed on a terminal does the same, and
// neither it nor the passwords appear in any output or file. (Without a
// terminal -J is refused: a unit test covers that.)
func TestAnsibleDiscoverVaultedPasswords(t *testing.T) {
	t.Parallel()
	requireAnsible(t)
	pwlab := newPasswordLab(t)

	e := newEnv(t)
	e.initStore()
	w := newAnsibleWorld(t, e)
	w.write("hosts.yml", fmt.Sprintf("all:\n  children:\n    pw:\n      hosts:\n%s", hostEntry("lab-pw",
		"ansible_host: "+pwlab.address, "ansible_user: lemano",
		w.vaulted(0, "ansible_password", pwlab.password), w.vaulted(0, "ansible_become_password", pwlab.password))))
	// From here on ansible.cfg has no vault password file: only what the
	// command line gives reaches Ansible.
	w.config("")
	e.setenv("ANSIBLE_NOCOLOR", "1")

	discover := []string{"ansible", "discover", "--accept-new-host-key", "-i", w.inv, "lab-pw"}
	with := func(extra ...string) []string {
		return append(append([]string{}, discover[:len(discover)-1]...), append(extra, "lab-pw")...)
	}

	bare := e.run(discover...)
	if bare.Code == 0 {
		t.Fatalf("lemano ansible discover with no vault password succeeded:\n%s", bare.output())
	}
	if !strings.Contains(bare.output(), "vault") {
		t.Errorf("the failure does not name the vault:\n%s", bare.output())
	}
	if strings.Contains(bare.output(), "Traceback") {
		t.Errorf("a traceback was printed:\n%s", bare.output())
	}

	ok := e.expect(0, with("--vault-password-file", w.vaultFile)...)
	t.Logf("lemano ansible discover --vault-password-file:\n%s", ok.output())

	// The password asked for once, on a terminal; nothing else is typed.
	asked := e.terminalAsking("Vault password: ", nil, []string{w.vaultPass}, with("-J")...)
	if asked.Code != 0 {
		t.Errorf("lemano ansible discover -J on a terminal: exit %d:\n%s", asked.Code, asked.Stdout)
	}

	w.scan(secrets{"the lab host's password": pwlab.password, "the vault password": w.vaultPass})
	w.assertNothingRecorded()
}

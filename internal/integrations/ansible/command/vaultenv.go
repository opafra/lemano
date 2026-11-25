// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/opafra/lemano/internal/integrations/ansible"
	"github.com/opafra/lemano/internal/term"
)

// askVaultVar is the variable the password script reads: it is set in the
// environment of the processes this program starts, and nowhere else.
const askVaultVar = "LEMANO_ANSIBLE_VAULT_PASSWORD"

// vaultAskFlags are the names of the option that asks for the vault
// password, as ansible-playbook knows them.
var vaultAskFlags = []string{"--ask-vault-pass", "--ask-vault-password", "-J"}

// vaultStart is what the vault options of a command line come to once
// they are applied.
type vaultStart struct {
	// files are the password files to give the Ansible commands this
	// program starts itself: the ones named, and the script that gives the
	// password asked for.
	files []string
	// env is added to the environment of lemano, so that every Ansible
	// command below it takes the same vault settings.
	env []string
	// stop removes the script and forgets the password.
	stop func()
}

// startVault applies --vault-id, --vault-password-file and
// --ask-vault-pass of a command that starts Ansible commands and lemano.
//
// The password, when asked for, is read once on the controlling terminal
// without echo. It goes into the environment of this program, which every
// process it starts inherits, and a script in a private folder prints it
// from there: it is on no command line and in no file. The script goes
// into the vault identities the Ansible commands below are given, next to
// the options named, in ANSIBLE_VAULT_IDENTITY_LIST (see
// [ansible.VaultIdentityList]).
func (a *app) startVault(ctx context.Context, ids, files []string, ask bool) (vaultStart, error) {
	none := vaultStart{files: files, stop: func() {}}
	for _, id := range ids {
		// Ansible asks on its own prompt for "prompt" and for the older
		// "prompt_ask_vault_pass", with or without a label.
		source := id
		if _, after, ok := strings.Cut(id, "@"); ok {
			source = after
		}
		if source == "prompt" || source == "prompt_ask_vault_pass" {
			return none, usagef("--vault-id %s would ask on Ansible's own prompt, which lemano's commands cannot show: "+
				"use --ask-vault-pass to be asked once, or --vault-password-file", id)
		}
	}
	if len(ids)+len(files) == 0 && !ask {
		return none, nil
	}
	cwd, _ := os.Getwd()
	configured := a.opts.ConfiguredVault
	if configured == nil {
		configured = ansible.ConfiguredVault
	}
	cfg := configured(ctx, cwd)
	if _, err := ansible.VaultIdentityList(cfg, ids, files); err != nil {
		return none, usagef("%v", err)
	}
	st := vaultStart{files: append([]string(nil), files...), stop: func() {}}
	if ask {
		script, stop, err := a.askVaultScript()
		if err != nil {
			return none, err
		}
		st.files = append(st.files, script)
		st.stop = stop
	}
	list, err := ansible.VaultIdentityList(cfg, ids, st.files)
	if err != nil {
		st.stop()
		return none, usagef("%v", err)
	}
	st.env = []string{ansible.VaultIdentityListVar + "=" + list}
	return st, nil
}

// askVaultScript asks for the vault password and makes the script that
// prints it. The returned function removes the script and the password.
func (a *app) askVaultScript() (script string, stop func(), err error) {
	read := a.opts.ReadPassword
	if read == nil {
		read = term.ReadPassword
	}
	pw, err := read("Vault password: ")
	if errors.Is(err, term.ErrNoTerminal) {
		return "", nil, usagef("no terminal to ask the vault password on: give --vault-password-file FILE")
	}
	if err != nil {
		return "", nil, fmt.Errorf("%w: give --vault-password-file", err)
	}
	defer clear(pw)
	if len(bytes.TrimSpace(pw)) == 0 {
		return "", nil, usagef("the vault password is empty")
	}
	dir, err := os.MkdirTemp("", "lemano-vault-")
	if err != nil {
		return "", nil, fmt.Errorf("make a private folder for the vault password script: %w", err)
	}
	// The script holds no secret: it prints a variable. Its name does not
	// end in -client, which Ansible would take for a script that is given
	// vault identities.
	script = filepath.Join(dir, "vault-password")
	body := "#!/bin/sh\nprintf '%s\\n' \"$" + askVaultVar + "\"\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil { //nolint:gosec // G306: a script, which must run
		_ = os.RemoveAll(dir)
		return "", nil, fmt.Errorf("write the vault password script: %w", err)
	}
	if err := os.Setenv(askVaultVar, string(pw)); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, fmt.Errorf("keep the vault password for the commands below: %w", err)
	}
	return script, func() {
		_ = os.Unsetenv(askVaultVar)
		_ = os.RemoveAll(dir)
	}, nil
}

// isAskFlag reports whether a is an option that asks for the vault
// password.
func isAskFlag(a string) bool {
	for _, f := range vaultAskFlags {
		if a == f {
			return true
		}
	}
	return false
}

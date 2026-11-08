// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"os"
	"strings"

	"github.com/opafra/lemano/internal/integrations/ansible"
)

// vaultStart is what the vault options of a command line come to once
// they are applied.
type vaultStart struct {
	// files are the password files to give the Ansible commands this
	// program starts itself.
	files []string
	// env is added to the environment of lemano, so that every Ansible
	// command below it takes the same vault settings.
	env []string
	// stop releases what the options needed.
	stop func()
}

// startVault applies --vault-id and --vault-password-file of a command
// that starts Ansible commands and lemano: lemano and the Ansible
// processes it starts in turn (the one that reads a login or sudo password
// from the inventory, for one) take the same vault settings through
// ANSIBLE_VAULT_IDENTITY_LIST, built by [ansible.VaultIdentityList].
// Ansible itself adds ANSIBLE_VAULT_PASSWORD_FILE and ansible.cfg's
// settings to them.
func (a *app) startVault(ctx context.Context, ids, files []string) (vaultStart, error) {
	none := vaultStart{files: files, stop: func() {}}
	for _, id := range ids {
		if _, source, ok := strings.Cut(id, "@"); (ok && source == "prompt") || id == "prompt" {
			return none, usagef("--vault-id %s would ask on Ansible's own prompt, which lemano's commands cannot show: "+
				"use a --vault-password-file", id)
		}
	}
	if len(ids)+len(files) == 0 {
		return none, nil
	}
	cwd, _ := os.Getwd()
	configured := a.opts.ConfiguredVault
	if configured == nil {
		configured = ansible.ConfiguredVault
	}
	list, err := ansible.VaultIdentityList(configured(ctx, cwd), ids, files)
	if err != nil {
		return none, usagef("%v", err)
	}
	st := none
	st.env = []string{ansible.VaultIdentityListVar + "=" + list}
	return st, nil
}

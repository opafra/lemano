// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"github.com/spf13/pflag"

	"github.com/opafra/lemano/internal/integrations/ansible"
)

// vaultFlags are the vault options of the commands that run Ansible: the
// same names and meaning as ansible-playbook's. They name where a vault
// password is, never a password.
type vaultFlags struct {
	ids, files []string
}

// register adds --vault-id and --vault-password-file to f.
func (v *vaultFlags) register(f *pflag.FlagSet) {
	f.StringArrayVar(&v.ids, "vault-id", nil, "the vault identity to use, as ansible-playbook --vault-id takes it (repeatable)")
	f.StringArrayVar(&v.files, "vault-password-file", nil, "a file (or script) that gives the vault password, as ansible-playbook takes it (repeatable)")
}

// query returns q with the vault options added.
func (v vaultFlags) query(q ansible.Query) ansible.Query {
	q.VaultIDs, q.VaultPasswordFiles = v.ids, v.files
	return q
}

// vaultOf returns the vault options a list of Ansible's own flags holds.
func vaultOf(extra []string) vaultFlags {
	_, ids, files := scanSettings(extra)
	return vaultFlags{ids: ids, files: files}
}

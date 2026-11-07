// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

// ImportRequest asks for the hosts of an Ansible inventory to be
// turned into targets.
type ImportRequest struct {
	// Inventories are the -i values of ansible-inventory, as given. Empty
	// means Ansible's own default. Not with FromJSON.
	Inventories []string `json:"inventories,omitempty"`
	// Limit is an Ansible host pattern, as --limit takes it. Not with
	// FromJSON.
	Limit string `json:"limit,omitempty"`
	// VaultIDs and VaultPasswordFiles are the --vault-id and
	// --vault-password-file values, as ansible-playbook takes them: they
	// decrypt the vaulted values of the inventory. Not with FromJSON.
	VaultIDs           []string `json:"vaultIds,omitempty"`
	VaultPasswordFiles []string `json:"vaultPasswordFiles,omitempty"`
	// FromJSON is a file holding the output of ansible-inventory --list;
	// when set, Ansible is not run, and a value that only Ansible can
	// evaluate (a template, a vault-encrypted value) is not resolved.
	FromJSON string `json:"fromJson,omitempty"`
	// Out is the generated file to write. The import rewrites it and never
	// touches a file it did not generate. Empty asks for a preview: the
	// content is in the response and nothing is written.
	Out string `json:"out,omitempty"`
	// Prune drops from Out the hosts that are gone from the inventory.
	Prune bool `json:"prune,omitempty"`
}

// ImportResponse says what an import did. It holds no value taken
// from the inventory other than host, group and variable names, and the
// targets' own content in a preview.
type ImportResponse struct {
	// Out is the file the import wrote, or would have; empty for a preview.
	Out string `json:"out"`
	// Source says where the inventory came from.
	Source string `json:"source"`
	// Written is set when Out was written; it is not when nothing in it
	// would change, nor for a preview.
	Written bool `json:"written"`
	// Content is the generated file, for a preview.
	Content string `json:"content,omitempty"`
	// Hosts is the number of hosts in the inventory.
	Hosts int `json:"hosts"`
	// Added, Updated and Unchanged name the targets imported.
	Added     []string `json:"added"`
	Updated   []string `json:"updated"`
	Unchanged []string `json:"unchanged"`
	// Removed names the targets the file held whose hosts the inventory no
	// longer has; Pruned says whether they were dropped from the file.
	Removed []string `json:"removed"`
	Pruned  bool     `json:"pruned"`
	// Retained names the targets the file held whose hosts are still in
	// the inventory but could not be imported this time: the file keeps
	// them, pruned or not.
	Retained []string `json:"retained"`
	// Renamed lists the hosts whose target name differs from their name in
	// the inventory.
	Renamed []ImportRename `json:"renamed"`
	// Skipped are the hosts left out, with the reason.
	Skipped []ImportSkip `json:"skipped"`
	// Warnings name what was not stored or not imported.
	Warnings []ImportWarning `json:"warnings"`
	// BadGroups are the groups that cannot be a label.
	BadGroups []ImportBadGroup `json:"badGroups"`
	// Referenced are the password variables that became ansible://
	// references in the targets: information, since the password is asked
	// of Ansible at each use and never stored.
	Referenced []ImportReference `json:"referenced"`
	// Unchecked are target files that did not load, so that their names
	// could not be checked against the import's.
	Unchecked []string `json:"unchecked"`
}

// The kinds of an [ImportSkip].
const (
	// ImportSkipNotSSH: the host is not reached over SSH.
	ImportSkipNotSSH = "notSSH"
	// ImportSkipFailed: the host should be a target and could not be made
	// one: the inventory has a value Ansible cannot evaluate or a target
	// cannot hold.
	ImportSkipFailed = "failed"
)

// ImportSkip is a host that was not imported.
type ImportSkip struct {
	// Host is the host's name in the inventory, Name the target name it
	// would have.
	Host   string `json:"host"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
	// Kind is ImportSkipNotSSH or ImportSkipFailed.
	Kind string `json:"kind"`
}

// ImportRename is a host whose target name differs from its inventory name,
// and why. Label says whether the inventory name is kept in a label of the
// target, or in a comment of its document.
type ImportRename struct {
	Inventory string `json:"inventory"`
	Name      string `json:"name"`
	Reason    string `json:"reason"`
	Label     bool   `json:"label"`
}

// ImportWarning is something left out of an import: Variable is the
// variable or ssh option, never its value.
type ImportWarning struct {
	Host     string `json:"host"`
	Variable string `json:"variable"`
	Message  string `json:"message"`
}

// ImportReference is a password variable of a host that became a reference:
// Variable is the variable's name, never its value.
type ImportReference struct {
	Host     string `json:"host"`
	Variable string `json:"variable"`
	Message  string `json:"message"`
}

// ImportBadGroup is a group that cannot be a label, and the number of
// hosts that are in it.
type ImportBadGroup struct {
	Group  string `json:"group"`
	Reason string `json:"reason"`
	Hosts  int    `json:"hosts"`
}

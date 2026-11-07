// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"slices"
	"testing"
)

// The vault options go to every Ansible command the inventory is read
// with, joined to their flags with '='.
func TestQueryVaultOptions(t *testing.T) {
	q := Query{
		Inventories:        []string{"hosts.yml"},
		Limit:              "web",
		VaultIDs:           []string{"prod@.vault-prod", "dev@prompt"},
		VaultPasswordFiles: []string{".vault-pass", "-odd"},
	}
	want := []string{
		"--inventory=hosts.yml", "--limit=web",
		"--vault-id=prod@.vault-prod", "--vault-id=dev@prompt",
		"--vault-password-file=.vault-pass", "--vault-password-file=-odd",
	}
	if got := q.selection(); !slices.Equal(got, want) {
		t.Errorf("selection = %q, want %q", got, want)
	}
	if got := q.Args(); !slices.Equal(got, append([]string{"--list"}, want...)) {
		t.Errorf("Args = %q", got)
	}
	if got := evalArgs(q); !containsAll(got, want) {
		t.Errorf("the evaluation args %q miss some of %q", got, want)
	}
	if got := (Query{}).selection(); len(got) != 0 {
		t.Errorf("selection without options = %q", got)
	}
}

func containsAll(got, want []string) bool {
	for _, w := range want {
		if !slices.Contains(got, w) {
			return false
		}
	}
	return true
}

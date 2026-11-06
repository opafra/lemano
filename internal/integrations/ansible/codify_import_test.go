// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path/filepath"
	"slices"
	"testing"
)

// The scan lists an imported playbook's plays where it is imported: the
// play that lists roles is matched to its own hosts, not to those of the
// play at the same place in the file.
func TestRolePlayAfterImport(t *testing.T) {
	dir := t.TempDir()
	site := filepath.Join(dir, "site.yml")
	c := &codifier{
		created: map[string][]byte{
			site:                           []byte("- import_playbook: base.yml\n- hosts: web\n  roles: [nginx]\n"),
			filepath.Join(dir, "base.yml"): []byte("- hosts: all\n  tasks: []\n- hosts: db\n  tasks: []\n"),
		},
		hosts: []CodifyHost{{Host: "web1"}},
		opts: CodifyOptions{Playbooks: []string{site}, Plays: []ScanPlay{
			{Hosts: []string{"web1", "db1"}}, {Hosts: []string{"db1"}}, {Hosts: []string{"web1"}},
		}},
	}
	if i, others := c.rolePlay(); i != 1 || others != nil {
		t.Errorf("rolePlay() = %d, %q; want 1, none", i, others)
	}

	// An import that cannot be read before the run: the plays after it
	// count as running on every host of the playbook.
	c.created[site] = []byte("- import_playbook: \"{{ base }}\"\n- hosts: web\n  roles: [nginx]\n")
	if _, others := c.rolePlay(); !slices.Equal(others, []string{"db1"}) {
		t.Errorf("others = %q, want [db1]", others)
	}
}

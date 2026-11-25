// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import "testing"

// A command line that passes a password as an argument is not kept or
// shown, as one that holds a credential assignment is not.
func TestCommandMayBeShown(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/usr/bin/mysql -uroot -pHunter2xyz": false,
		"sshpass -p Hunter2xyz ssh host":     false,
		"PGPASSWORD=Hunter2xyz psql":         false,
		"/usr/sbin/ufw allow 22/tcp":         true,
		"ssh -p 2222 host":                   true,
	} {
		if got := commandMayBeShown(cmd); got != want {
			t.Errorf("commandMayBeShown(%q) = %v, want %v", cmd, got, want)
		}
	}
}

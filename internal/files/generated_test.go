// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "testing"

// TestIsGenerated checks that the shipped places match links and files
// that tools write, and only links where the place says so.
func TestIsGenerated(t *testing.T) {
	for _, c := range []struct {
		path, typ string
		want      bool
	}{
		{"/etc/alternatives/awk", "symlink", true},
		{"/etc/alternatives/awk", "file", false},
		{"/etc/systemd/system/multi-user.target.wants/a.service", "symlink", true},
		{"/etc/systemd/system/a.service", "symlink", false},
		{"/etc/rc2.d/S01ssh", "symlink", true},
		{"/etc/ssl/certs/ca-certificates.crt", "file", true},
		{"/etc/ssl/certs/mine.pem", "file", false},
		{"/etc/shadow-", "file", true},
		{"/etc/ssh/ssh_host_ed25519_key.pub", "file", true},
		{"/etc/ssh/sshd_config", "file", false},
	} {
		if got := IsGenerated(c.path, c.typ); got != c.want {
			t.Errorf("IsGenerated(%q, %q) = %v, want %v", c.path, c.typ, got, c.want)
		}
	}
}

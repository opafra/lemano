// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "testing"

func TestSSHServerFiles(t *testing.T) {
	for p, c := range map[string][3]bool{
		// socket, server, listen
		"/etc/systemd/system/ssh.socket.d/any-name.conf": {true, true, true},
		"/etc/systemd/system/sshd.socket.d/x.conf":       {true, true, true},
		"/etc/systemd/system/ssh.socket":                 {true, true, true},
		"/etc/systemd/system/other.socket.d/x.conf":      {false, false, false},
		"/etc/systemd/system/ssh.socket.wants/x":         {false, false, false},
		"/etc/systemd/system/ssh.service.d/x.conf":       {false, true, true},
		"/etc/systemd/system/sshd.service":               {false, false, true},
		"/etc/ssh/sshd_config.d/10.conf":                 {false, true, true},
		"/etc/systemd/system/cron.service":               {false, false, false},
	} {
		if got := SSHSocketFile(p); got != c[0] {
			t.Errorf("SSHSocketFile(%q) = %v", p, got)
		}
		if got := SSHServerFile(p); got != c[1] {
			t.Errorf("SSHServerFile(%q) = %v", p, got)
		}
		if got := SSHListenFile(p); got != c[2] {
			t.Errorf("SSHListenFile(%q) = %v", p, got)
		}
	}
}

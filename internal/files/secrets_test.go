// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "testing"

func TestHoldsSecrets(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/etc/crontab", true},
		{"/etc/cron.d/backup", true},
		{"/etc/cron.d", true},
		{"/var/spool/cron/crontabs/root", true},
		{"/etc/sudoers", true},
		{"/etc/sudoers.d/90-cloud-init", true},
		{"/etc/fstab", true},
		{"/root/.ssh/authorized_keys", true},
		{"/home/alice/.ssh/authorized_keys2", true},
		{"/etc/ssh/sshd_config", true},
		{"/etc/ssh/sshd_config.d/50-cloud-init.conf", true},
		{"/etc/ssh/ssh_config", false},
		{"/etc/hosts", false},
		{"/etc/cron.daily/logrotate", false},
		{"/etc/crontab.bak", false},
		{"/etc/cron.dx/backup", false},
		{"/etc/fstab.d/x", false},
		{"/etc/ssh/ssh_known_hosts", false},
		{"/etc//cron.d/../cron.d/backup", true},
	}
	for _, tt := range tests {
		if got := HoldsSecrets(tt.path); got != tt.want {
			t.Errorf("HoldsSecrets(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

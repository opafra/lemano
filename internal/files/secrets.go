// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"path"
	"strings"
)

// secretBearingPaths are the files and folders that hold what other kinds
// and facts keep sealed: the commands of crontabs and sudo rules, the
// options of mounts (a CIFS password), the command of an authorized key,
// the sshd settings that hold a command or a secret (ForceCommand).
// Lemano stores a keyed hash in place of that text and never prints it;
// the file's content is where the text is, so a diff shows it only when
// asked to show secrets, however readable the file is.
var secretBearingPaths = []string{
	"/etc/crontab", "/etc/anacrontab", "/etc/cron.d", "/var/spool/cron",
	"/etc/sudoers", "/etc/sudoers.d",
	"/etc/fstab",
	"/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d",
}

// HoldsSecrets reports whether the file at the absolute path p is one
// whose content holds what Lemano seals elsewhere: a crontab, a sudoers
// file, the table of mounts, sshd's configuration, or a list of authorized
// SSH keys (named authorized_keys or authorized_keys2, anywhere).
func HoldsSecrets(p string) bool {
	p = path.Clean(p)
	if base := path.Base(p); base == "authorized_keys" || base == "authorized_keys2" {
		return true
	}
	for _, s := range secretBearingPaths {
		if p == s || strings.HasPrefix(p, s+"/") {
			return true
		}
	}
	return false
}

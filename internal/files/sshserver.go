// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "strings"

// localUnitDir is where units written or overridden on the host live.
const localUnitDir = "/etc/systemd/system/"

// SSHConfigFile reports whether a file is the SSH server's configuration.
func SSHConfigFile(p string) bool {
	return p == "/etc/ssh/sshd_config" || strings.HasPrefix(p, "/etc/ssh/sshd_config.d/")
}

// SSHSocketFile reports whether a file written on the host defines or
// overrides the socket of the SSH server: the unit itself or a drop-in.
// No Service object holds it (sockets are not read as services), so the
// files of the folder of local units cannot be left to the services.
func SSHSocketFile(p string) bool {
	for _, u := range []string{"ssh.socket", "sshd.socket"} {
		if p == localUnitDir+u || strings.HasPrefix(p, localUnitDir+u+".d/") {
			return true
		}
	}
	return false
}

// SSHServerFile reports whether a file decides what the SSH server
// listens on: its configuration, its socket, or a drop-in of its service.
func SSHServerFile(p string) bool {
	if SSHConfigFile(p) || SSHSocketFile(p) {
		return true
	}
	for _, d := range []string{"ssh.service.d/", "sshd.service.d/"} {
		if strings.HasPrefix(p, localUnitDir+d) {
			return true
		}
	}
	return false
}

// SSHListenFile reports whether a file can change where the SSH server
// listens or whether it starts: everything SSHServerFile holds, and a
// whole-file override of its service unit. A wrong one can cut the host
// off like a wrong configuration does.
func SSHListenFile(p string) bool {
	return SSHServerFile(p) || p == localUnitDir+"ssh.service" || p == localUnitDir+"sshd.service"
}

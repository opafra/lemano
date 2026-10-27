// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package ansibleinv

import (
	"os/exec"
	"syscall"
)

// configureProcess puts the command in a process group of its own and, when
// it is stopped, kills the whole group: a dynamic inventory is a script
// that starts other programs, which must not outlive a timeout.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

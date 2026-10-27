// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix

package connector

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// DetachCommand makes cmd start in a session of its own, without a
// controlling terminal: a local command that would prompt (for a
// password, say) fails instead of waiting on the terminal for ever, and
// the command with all its children can be killed as one process group.
func DetachCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// KillCommand kills the process group of a command started with
// [DetachCommand]: the command and every child it left running.
func KillCommand(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	// The session leader's process ID is the group's ID.
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

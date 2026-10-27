// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build !unix

package connector

import "os/exec"

// DetachCommand does nothing on systems without Unix sessions: the
// command keeps the console it inherits.
func DetachCommand(*exec.Cmd) {}

// KillCommand kills the command's own process; its children, if any, are
// left to end with their pipes.
func KillCommand(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}

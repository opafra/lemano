// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build !unix

package ansible

import "os/exec"

// configureProcess has nothing to do where there are no process groups:
// the command is killed by the standard library when it is stopped.
func configureProcess(*exec.Cmd) {}

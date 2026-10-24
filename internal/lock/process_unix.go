// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build unix && !linux

package lock

import (
	"errors"
	"syscall"
	"time"
)

// processGone reports whether the process pid is certainly gone. Outside
// Linux there is no portable way to read when a process started, so only
// the plain existence test is made, and the lock of a holder whose process
// ID was reused stays until someone force-unlocks it. It answers false
// when unsure. The acquisition time is not used.
func processGone(pid int, _ time.Time) bool {
	if pid <= 0 {
		// kill(0, 0) would signal this process's own group.
		return false
	}
	// Signal 0 sends nothing and only checks. EPERM means the process
	// exists but belongs to another user.
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

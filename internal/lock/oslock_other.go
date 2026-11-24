// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build !unix

package lock

import "errors"

// osLock is the lock the kernel drops with its holder; this system has no
// such lock here, so a holder never proves it is alive by one and the
// process identity alone judges it.
type osLock struct{}

func takeOSLock(string) (*osLock, bool, error) {
	return nil, false, errors.New("no operating system lock on this system")
}

func (*osLock) release() {}

// osLocksSupported says whether this system has the lock.
const osLocksSupported = false

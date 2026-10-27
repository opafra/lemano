// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly)

package term

import (
	"errors"
	"os"
)

// noEcho cannot turn echo off on this system: a password is never read
// with echo on, so there is no prompt here.
func noEcho(*os.File) (func(), error) {
	return nil, errors.New("not supported on this system")
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

package term

import "golang.org/x/sys/unix"

const (
	ioctlGet = unix.TCGETS
	ioctlSet = unix.TCSETS
)

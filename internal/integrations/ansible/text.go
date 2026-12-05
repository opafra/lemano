// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

package ansible

import "strings"

// oneLine keeps a text on one line: each control character, a newline
// included, becomes a space.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

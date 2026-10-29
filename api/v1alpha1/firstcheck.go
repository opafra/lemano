// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import (
	"fmt"
	"strings"
)

// FirstPackageCheckShown is how many paths of each list the line of a
// first package check names; the rest are counted.
const FirstPackageCheckShown = 5

// FirstPackageCheckText says what a target's first full package check
// found, in one line, as the commands show it, or "" when there is
// nothing to say: "first full package check: 2 package files differ from
// their package (a, b); 1 missing (c)".
func FirstPackageCheckText(f *FirstPackageCheck) string {
	if f == nil || len(f.Differ)+len(f.Missing) == 0 {
		return ""
	}
	list := func(paths []string) string {
		shown := paths[:min(len(paths), FirstPackageCheckShown)]
		s := strings.Join(shown, ", ")
		if n := len(paths) - len(shown); n > 0 {
			s += fmt.Sprintf(" and %d more", n)
		}
		return s
	}
	var parts []string
	if n := len(f.Differ); n == 1 {
		parts = append(parts, "1 package file differs from its package ("+list(f.Differ)+")")
	} else if n > 1 {
		parts = append(parts, fmt.Sprintf("%d package files differ from their package (%s)", n, list(f.Differ)))
	}
	if n := len(f.Missing); n > 0 {
		parts = append(parts, fmt.Sprintf("%d missing (%s)", n, list(f.Missing)))
	}
	return "first full package check: " + strings.Join(parts, "; ")
}

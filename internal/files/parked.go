// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"slices"
	"strings"
)

// ParkedCopiesField is the File status field that lists a file's parked
// copies, sorted by path.
const ParkedCopiesField = "parkedCopies"

// parkedSuffixes are the suffixes package managers give the copies they
// park beside a configuration file: dpkg's .dpkg-new, .dpkg-old and
// .dpkg-dist (and .dpkg-tmp, .dpkg-bak), ucf's .ucf-new, .ucf-old and
// .ucf-dist, rpm's .rpmnew, .rpmsave and .rpmorig, and pacman's .pacnew,
// .pacsave and .pacorig.
var parkedSuffixes = []string{
	".dpkg-new", ".dpkg-old", ".dpkg-dist", ".dpkg-tmp", ".dpkg-bak",
	".ucf-new", ".ucf-old", ".ucf-dist",
	".rpmnew", ".rpmsave", ".rpmorig",
	".pacnew", ".pacsave", ".pacorig",
}

// ParkedBase returns the file a parked copy belongs to, and whether p is
// a parked copy at all.
func ParkedBase(p string) (string, bool) {
	for _, s := range parkedSuffixes {
		if base, ok := strings.CutSuffix(p, s); ok && base != "" && !strings.HasSuffix(base, "/") {
			return base, true
		}
	}
	return "", false
}

// FoldParked takes the paths of the File objects of a pass and returns
// the parked copies to drop and, for each file that has parked copies,
// their paths in order. A parked copy whose file does not exist stays a
// file of its own: there is nothing to attach it to.
func FoldParked(paths []string) (drop map[string]bool, parked map[string][]string) {
	exists := make(map[string]bool, len(paths))
	for _, p := range paths {
		exists[p] = true
	}
	drop = map[string]bool{}
	parked = map[string][]string{}
	for _, p := range paths {
		base, ok := ParkedBase(p)
		if !ok || !exists[base] {
			continue
		}
		drop[p] = true
		parked[base] = append(parked[base], p)
	}
	for _, list := range parked {
		slices.Sort(list)
	}
	return drop, parked
}

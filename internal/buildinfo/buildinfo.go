// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package buildinfo names the version of a running program. A release
// build stamps the version with a linker flag; a build by go install
// stamps nothing, so the version of the module that Go recorded is used.
package buildinfo

import "runtime/debug"

// Unstamped is the version of a build that nothing named.
const Unstamped = "dev"

// Version returns stamped, the version a build set with a linker flag,
// unless it is still Unstamped: then it returns the module version that
// go install recorded in the binary, or Unstamped when there is none (a
// build from a checkout records "(devel)").
func Version(stamped string) string {
	if stamped != Unstamped {
		return stamped
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return stamped
	}
	return fromModule(stamped, info.Main.Version)
}

// fromModule picks the version to report given the module version that
// the build recorded.
func fromModule(stamped, module string) string {
	if module == "" || module == "(devel)" {
		return stamped
	}
	return module
}

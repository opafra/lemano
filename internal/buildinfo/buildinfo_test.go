// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package buildinfo

import "testing"

func TestFromModule(t *testing.T) {
	for _, tc := range []struct{ name, stamped, module, want string }{
		{"installed at a tag", Unstamped, "v0.1.0", "v0.1.0"},
		{"installed at a pseudo-version", Unstamped, "v0.1.1-0.20261114120000-abcdef123456", "v0.1.1-0.20261114120000-abcdef123456"},
		{"built from a checkout", Unstamped, "(devel)", Unstamped},
		{"no module version", Unstamped, "", Unstamped},
	} {
		if got := fromModule(tc.stamped, tc.module); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestVersionKeepsAStampedVersion(t *testing.T) {
	if got := Version("0.1.0"); got != "0.1.0" {
		t.Errorf("a stamped version must be kept: got %q", got)
	}
}

// Under go test the binary records "(devel)" (or no version), so an
// unstamped build reports the fallback.
func TestVersionUnstamped(t *testing.T) {
	if got := Version(Unstamped); got != Unstamped {
		t.Errorf("got %q, want %q", got, Unstamped)
	}
}

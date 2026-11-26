// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strconv"
	"strings"
	"testing"
)

// TestAttributionSudoRs checks that a command the login user runs through
// the real sudo of a host that has the Rust sudo is attributed with its
// command: the journal's process and executable of that program are among
// those the attribution trusts.
func TestAttributionSudoRs(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	leaseExclusive(t, hostRevertUbuntu)
	const conf = "/etc/lemano-e2e-sudors.conf"
	r := newRevertCLI(t, hostRevertUbuntu, "", nil)
	h := r.h.with(t)
	h.cleanup("rm -f " + conf)
	t.Logf("sudo is %s", strings.TrimSpace(h.root("readlink -f \"$(command -v sudo)\"; sudo --version | head -1")))

	h.root("printf 'level=1\\n' > " + conf)
	before := r.discover()
	// The login user changes the file through sudo, not as root directly.
	h.root("runuser -u lemano -- sudo -n /usr/bin/sed -i s/1/2/ " + conf)
	after := r.discover()
	text := r.e.expect(0, "diff", r.name, strconv.FormatInt(before, 10), strconv.FormatInt(after, 10)).Stdout
	t.Logf("lemano diff:\n%s", text)
	if !strings.Contains(text, "File "+conf+": changed by lemano (sudo) at ") {
		t.Errorf("the command run through sudo is not attributed:\n%s", text)
	}
	if !strings.Contains(text, "sed -i s/1/2/ "+conf) {
		t.Errorf("the command line is not shown:\n%s", text)
	}
}

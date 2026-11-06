// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestNonUTF8FileName puts a file whose name is in Latin-1 (not valid
// UTF-8) and a link whose target is in Latin-1 under /etc: the pass leaves
// those two out with an error each, and the File kind is still read with
// every other file.
func TestNonUTF8FileName(t *testing.T) {
	t.Parallel()
	h := pickHost(t, true, "debian-13")
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	r.restore(t, `rm -f "/etc/lemano-caf$(printf '\351').conf" /etc/lemano-link`)
	r.must(t, `printf 'x\n' > "/etc/lemano-caf$(printf '\351').conf" && ln -sf "caf$(printf '\351').conf" /etc/lemano-link`, true)

	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	res := e.discover(7, h.name, "--accept-new-host-key")
	c := res.Coverage
	if c == nil || !slices.Contains(c.KindsRead, "File") || slices.Contains(c.KindsFailed, "File") || c.Objects["File"] == 0 {
		t.Fatalf("coverage = %+v, want File read with objects", c)
	}
	var named, link bool
	for _, pe := range res.Errors {
		if pe.Kind != "File" || !strings.Contains(pe.Message, "UTF-8") {
			continue
		}
		named = named || strings.Contains(pe.Scope, `lemano-caf\xe9.conf`)
		link = link || pe.Scope == "/etc/lemano-link"
	}
	if !named || !link {
		t.Errorf("errors = %+v, want one for the Latin-1 name and one for the link", res.Errors)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// TestAttributionSpoofedSudo checks that a line an ordinary user logs
// under sudo's name (logger -t sudo) is not taken for sudo's own: a file
// changed without sudo is not said to have been changed by a command the
// user only claimed in the journal, while one changed through the real
// sudo is.
func TestAttributionSpoofedSudo(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := pickHost(t, true, "debian-12")
	leaseExclusive(t, h.name)
	const forged, viaSudo = "/etc/lemano-e2e-forged.conf", "/etc/lemano-e2e-real.conf"
	r := newRemote(t, h)
	r.restore(t, "rm -f "+forged+" "+viaSudo)
	r.must(t, "printf 'level=1\\n' > "+forged+" && printf 'level=1\\n' > "+viaSudo, true)
	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	e.discover(0, h.name, "--accept-new-host-key")

	// The change is made by root outside sudo; the ordinary login user
	// then writes a sudo line for it into the journal.
	r.must(t, "printf 'level=2\\n' > "+forged, true)
	r.must(t, `logger -t sudo "root : TTY=pts/0 ; PWD=/ ; USER=root ; COMMAND=/usr/bin/tee `+forged+`"`, false)
	r.must(t, "sudo -n /usr/bin/sed -i s/1/2/ "+viaSudo, false)
	res := e.discover(0, h.name)
	if res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("pass = %+v, want generation 1", res)
	}
	text := e.expect(0, "diff", h.name, "0", "1").Stdout
	t.Logf("lemano diff:\n%s", text)
	if strings.Contains(text, "tee "+forged) || strings.Contains(text, "File "+forged+": changed by") {
		t.Errorf("the journal line the user logged under sudo's name is taken as sudo's:\n%s", text)
	}
	if !strings.Contains(text, "File "+viaSudo+": changed by "+h.conn.User+" (sudo) at ") {
		t.Errorf("the real sudo command is not attributed:\n%s", text)
	}
}

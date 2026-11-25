// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// attributionDiff is the part of diff -o json these tests read.
type attributionDiff struct {
	Objects     objectDiff             `json:"objects"`
	Attribution []v1alpha1.Attribution `json:"attribution"`
}

// TestAttribution checks that a file written through sudo is
// attributed to the sudo command, kept as its keyed hash, and on the
// Debian family a package installed by hand is attributed to dpkg's
// log, with its configuration file. The command line holds a marker
// that must appear nowhere lemano writes.
func TestAttribution(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	eachRootHost(t, func(t *testing.T, h labHost) {
		debian := platforms[h.name].family == "debian"
		const path = "/etc/lemano-e2e-attribution.conf"
		r := newRemote(t, h)
		r.restore(t, "rm -f "+path+"; if command -v dpkg >/dev/null && dpkg -s lemano-e2e >/dev/null 2>&1; then dpkg --purge lemano-e2e >/dev/null; fi")
		e := firstPass(t, h).env(t)

		marker := "lemano-e2e-secret-" + randomHex(t, 8)
		if debian {
			r.must(t, debPackage("1.0", "one"), true)
		}
		// As the login user, through sudo, as a person would.
		r.must(t, "printf 'level=1\\n' | sudo -n /usr/bin/env LEMANO_E2E_TOKEN="+marker+" /usr/bin/tee "+path+" >/dev/null", false)
		res := e.discover(0, h.name)
		if res.Generation == nil || *res.Generation != 1 {
			t.Fatalf("pass = %+v, want generation 1", res)
		}
		d := decode[attributionDiff](t, e.expect(0, "diff", h.name, "0", "1", "-o", "json"))
		byID := map[string]v1alpha1.Attribution{}
		for _, a := range d.Attribution {
			byID[a.ID] = a
			if a.DetectedBy != res.PassID {
				t.Errorf("%s: detected by %s, want %s", a.ID, a.DetectedBy, res.PassID)
			}
		}
		n := len(d.Objects.Added) + len(d.Objects.Changed) + len(d.Objects.Removed)
		if len(d.Attribution) != n {
			t.Errorf("%d attributions for %d changed objects", len(d.Attribution), n)
		}
		file := byID["File/"+path]
		if file.Confidence != v1alpha1.ConfidenceEvidence {
			t.Fatalf("%s = %+v, want evidence", path, file)
		}
		var sudo *v1alpha1.Evidence
		for i, ev := range file.Evidence {
			if ev.Source == "sudo" {
				sudo = &file.Evidence[i]
			}
		}
		// The command line stands in the store as a keyed hash; what the
		// diff shows says that there is one and nothing of it.
		if sudo == nil || sudo.User != h.conn.User || sudo.RunAs != "root" || sudo.Program != "/usr/bin/env" ||
			sudo.Command != "" || !slices.Equal(sudo.Sensitive, []string{"command"}) {
			t.Errorf("%s evidence = %+v, want the sudo command of %s, named sensitive and not shown", path, file.Evidence, h.conn.User)
		}
		if shown, err := json.Marshal(d.Attribution); err != nil || strings.Contains(string(shown), "hmac-sha256:") {
			t.Errorf("the attribution in diff -o json shows a keyed hash (%v):\n%s", err, shown)
		}
		if debian {
			for _, id := range []string{"Package/lemano-e2e", "File//etc/lemano-e2e.conf"} {
				a := byID[id]
				found := false
				for _, ev := range a.Evidence {
					found = found || (ev.Source == "dpkg" && ev.Action == "install" && ev.Package == "lemano-e2e" && ev.Version == "1.0")
				}
				if a.Confidence != v1alpha1.ConfidencePackage || !found {
					t.Errorf("%s = %+v, want package, from dpkg's log", id, a)
				}
			}
		}
		text := e.expect(0, "diff", h.name, "0", "1").Stdout
		if !strings.Contains(text, "Attribution:") || !strings.Contains(text, "File "+path+": added by "+h.conn.User+" (sudo)") {
			t.Errorf("diff text has no attribution:\n%s", text)
		}
		// The command line holds a token: it is left out, as a cron
		// command with a secret is.
		if strings.Contains(text, "sudo /usr/bin/env") || strings.Contains(text, "hmac-sha256:") {
			t.Errorf("diff text shows the sudo command line that holds a token:\n%s", text)
		}
		if hist := e.expect(0, "history", h.name).Stdout; !strings.Contains(hist, "who changed it:") {
			t.Errorf("history does not count the attributions:\n%s", hist)
		}
		s := secrets{"the sudo command's marker": marker}
		e.scanOutput(s)
		e.scanFiles(s, []string{e.keyPath()}, e.home, e.configHome, e.dataHome)
	})
}

// TestAttributionPlain checks what a person reads: a file changed with
// sudo sed, and a firewall rule added with sudo nft, are said to be
// changed by the user who ran them, with the command below, and the
// text names no pass and no confidence.
func TestAttributionPlain(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := pickHost(t, true, "debian-12")
	leaseExclusive(t, h.name)
	const path = "/etc/lemano-e2e-plain.conf"
	r := newRemote(t, h)
	r.restore(t, "rm -f "+path+"; nft delete table inet lemano_e2e_plain 2>/dev/null || true")
	r.must(t, "printf 'level=1\\n' > "+path, true)
	// The file belongs to this test's starting point, not to the shared
	// first discovery other tests start from, so the test reads the host
	// itself.
	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	e.discover(0, h.name, "--accept-new-host-key")

	r.must(t, "sudo -n /usr/bin/sed -i s/1/2/ "+path, false)
	r.must(t, "sudo -n nft add table inet lemano_e2e_plain && "+
		"sudo -n nft add chain inet lemano_e2e_plain input '{ type filter hook input priority 0 ; policy accept ; }' && "+
		"sudo -n nft add rule inet lemano_e2e_plain input tcp dport 8080 accept comment '\"lemano-e2e-plain\"'", false)
	res := e.discover(0, h.name)
	if res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("pass = %+v, want generation 1", res)
	}
	text := e.expect(0, "diff", h.name, "0", "1").Stdout
	t.Logf("lemano diff:\n%s", text)
	user := h.conn.User
	for _, want := range []string{
		"File " + path + ": changed by " + user + " (sudo) at ",
		"    sudo /usr/bin/sed -i s/1/2/ " + path,
		"FirewallRule lemano-e2e-plain: added by " + user + " (sudo) at ",
		"    sudo /usr/sbin/nft add rule inet lemano_e2e_plain input tcp dport 8080 accept comment",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the diff text lacks %q", want)
		}
	}
	for _, word := range []string{"evidence", res.PassID, "hmac-sha256", "(sensitive value)"} {
		if strings.Contains(text, word) {
			t.Errorf("the diff text holds %q", word)
		}
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
)

// TestSensitiveFieldsNeverStored adds, on a lab host, a cron entry, a sudo
// rule and a command alias, and an SSH key with a forced command, each
// hiding a marker secret, and checks that the marker never reaches the
// store, nor anything the binary prints, while the objects are recorded,
// stay unchanged on the next pass, and show as changed when the hidden
// value changes. The test changes the host, so it runs on its own, and it
// puts the host back.
func TestSensitiveFieldsNeverStored(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := pickHost(t, true, "debian-13")
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	marker := "hunter2-" + randomHex(t, 6)

	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	keyLine := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(sshPub)))
	sum := sha256.Sum256(sshPub.Marshal())
	keyID := "SshAuthorizedKey/root/SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])

	hadKeys := strings.TrimSpace(r.must(t, "if [ -e /root/.ssh/authorized_keys ]; then echo yes; else echo no; fi", true)) == "yes"
	restoreKeys := "sed -i '/lemano-e2e-sensitive/d' /root/.ssh/authorized_keys"
	if !hadKeys {
		restoreKeys = "rm -f /root/.ssh/authorized_keys"
	}
	r.restore(t, "rm -f /etc/cron.d/lemano-e2e-sensitive /etc/sudoers.d/lemano-e2e-sensitive\n"+
		"if [ -e /root/.ssh/authorized_keys ]; then "+restoreKeys+"; fi")

	e := firstPass(t, h).env(t)

	// write puts the three files on the host with value hidden in each.
	write := func(value string) {
		r.must(t, `umask 077
printf '%s\n' '30 2 * * * root /usr/bin/true --password `+value+`' > /etc/cron.d/lemano-e2e-sensitive
chmod 644 /etc/cron.d/lemano-e2e-sensitive
printf '%s\n' 'Cmnd_Alias LEMANO_E2E = /usr/bin/true --alias `+value+`' 'lemano-e2e ALL = (root) NOPASSWD: LEMANO_E2E, /usr/bin/true --token `+value+`' > /tmp/lemano-e2e-sudoers
visudo -cqf /tmp/lemano-e2e-sudoers
chmod 440 /tmp/lemano-e2e-sudoers
mv /tmp/lemano-e2e-sudoers /etc/sudoers.d/lemano-e2e-sensitive
mkdir -p /root/.ssh
chmod 700 /root/.ssh
touch /root/.ssh/authorized_keys
sed -i '/lemano-e2e-sensitive/d' /root/.ssh/authorized_keys
printf '%s\n' 'command="/usr/bin/true --key `+value+`",no-pty `+keyLine+` lemano-e2e-sensitive' >> /root/.ssh/authorized_keys
chmod 600 /root/.ssh/authorized_keys`, true)
	}

	write(marker)
	added := e.discover(0, h.name)
	if added.Result != "changed" || added.Objects == nil {
		t.Fatalf("after the change: result = %q, objects = %+v; want changed", added.Result, added.Objects)
	}
	sudoID := "SudoRule//etc/sudoers.d/lemano-e2e-sensitive"
	for _, id := range []string{sudoID, keyID} {
		if !slices.Contains(added.Objects.Added, id) {
			t.Errorf("added = %v, want %s among them", added.Objects.Added, id)
		}
	}
	if !slices.ContainsFunc(added.Objects.Added, func(id string) bool {
		return strings.HasPrefix(id, "Cron//etc/cron.d/lemano-e2e-sensitive/")
	}) {
		t.Errorf("added = %v, want the cron entry among them", added.Objects.Added)
	}

	// The same values: the same keyed hashes, nothing counted changed.
	if again := e.discover(0, h.name); again.Result != "unchanged" {
		t.Errorf("second pass: result = %q, objects = %+v; want unchanged", again.Result, again.Objects)
	}

	// Another hidden value: the sudo rule and the key change in place.
	write(marker + "-changed")
	changed := e.discover(0, h.name)
	if changed.Objects == nil || !slices.Contains(changed.Objects.Changed, sudoID) || !slices.Contains(changed.Objects.Changed, keyID) {
		t.Errorf("after a new hidden value: objects = %+v; want %s and %s changed", changed.Objects, sudoID, keyID)
	}

	// What people read: the table, the diff, the history, the target.
	e.expect(0, "discover", h.name, "-f", e.targetsDir)
	// Acceptance item 1 of L1.2: the diff names the changed fields, and a
	// sensitive one shows as changed with no value, not even its keyed
	// hash.
	text := e.expect(0, "diff", h.name, "1", "2")
	if want := "  ~ " + keyID + "\n      ~ status.command: (sensitive value)\n"; !strings.Contains(text.Stdout, want) {
		t.Errorf("diff 1 2 does not say %q:\n%s", want, text.Stdout)
	}
	d := e.diff(h.name, "1", "2")
	wantKey := []fieldChange{{Path: "/status/command", Op: "replace", Sensitive: true}}
	if !slices.EqualFunc(d.Objects.Fields[keyID], wantKey, sameFieldChange) {
		t.Errorf("diff 1 2 fields of %s = %+v, want %+v", keyID, d.Objects.Fields[keyID], wantKey)
	}
	if fields := d.Objects.Fields[sudoID]; len(fields) == 0 || !slices.ContainsFunc(fields, func(f fieldChange) bool { return f.Sensitive }) {
		t.Errorf("diff 1 2 fields of %s = %+v, want sensitive commands among them", sudoID, fields)
	}
	// The keyed hashes a File record holds for content are shown; those
	// that stand for a sensitive value are not.
	for id, fields := range d.Objects.Fields {
		for _, f := range fields {
			if (f.Sensitive && (f.From != nil || f.To != nil)) ||
				((id == keyID || id == sudoID) && strings.Contains(string(f.From)+string(f.To), "hmac-sha256:")) {
				t.Errorf("diff 1 2 field %+v of %s shows a sensitive value", f, id)
			}
		}
	}
	e.expect(0, "history", h.name, "--passes")
	e.expect(0, "get", "target", h.name, "-o", "json")
	e.expect(0, "verify", h.name)

	if strings.Contains(e.allOutput(), marker) {
		t.Errorf("the output of the binary holds the marker %q", marker)
	}
	if strings.Contains(readStore(t, e), marker) {
		t.Errorf("the store holds the marker %q", marker)
	}
}

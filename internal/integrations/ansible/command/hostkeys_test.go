// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"crypto/ed25519"
	"net"
	"os"
	"path/filepath"
	"testing"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// TestEntryForNamesOneHost checks that a key found under a shared or
// wildcard entry is copied for the recorded host alone: another host
// Lemano pinned with another key must still refuse the found key.
func TestEntryForNamesOneHost(t *testing.T) {
	found := newKey(t, 1)
	pinned := newKey(t, 2)
	authorized := string(gossh.MarshalAuthorizedKey(found))
	for _, line := range []string{
		"web1,web2 " + authorized,
		"*.example.com " + authorized,
		"!bad.example.com,* " + authorized,
	} {
		e, ok := entryFor("web1.example.com", []byte(line))
		if !ok {
			t.Fatalf("%q: no entry", line)
		}
		file := filepath.Join(t.TempDir(), "known_hosts")
		ours := knownhosts.Line([]string{"web2"}, pinned) + "\n" +
			knownhosts.Line([]string{"other.example.com"}, pinned) + "\n" + string(e) + "\n"
		if err := os.WriteFile(file, []byte(ours), 0o600); err != nil {
			t.Fatal(err)
		}
		cb, err := knownhosts.New(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := cb("web1.example.com:22", placeholder, found); err != nil {
			t.Errorf("%q: the recorded host refuses its key: %v", line, err)
		}
		for _, other := range []string{"web2:22", "other.example.com:22"} {
			if err := cb(other, placeholder, found); err == nil {
				t.Errorf("%q: %s now accepts the key found for web1.example.com", line, other)
			}
		}
	}
	for _, bad := range []string{"", "web1", "web1 ssh-ed25519 notbase64"} {
		if _, ok := entryFor("web1", []byte(bad)); ok {
			t.Errorf("%q: made an entry", bad)
		}
	}
}

// placeholder stands in for the remote address: the database matches the
// host name it is given.
var placeholder net.Addr = &net.TCPAddr{IP: net.IPv4zero}

func newKey(t *testing.T, seed byte) gossh.PublicKey {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(append(make([]byte, ed25519.SeedSize-1), seed))
	key, err := gossh.NewPublicKey(priv.Public())
	if err != nil {
		t.Fatal(err)
	}
	return key
}

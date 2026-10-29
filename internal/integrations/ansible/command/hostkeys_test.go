// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"crypto/ed25519"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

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

func writeFile(t *testing.T, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(f, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

// accepts reports whether Lemano's file accepts key for host.
func accepts(t *testing.T, ours, host string, key gossh.PublicKey) bool {
	t.Helper()
	cb, err := knownhosts.New(ours)
	if err != nil {
		t.Fatal(err)
	}
	return cb(net.JoinHostPort(host, "22"), placeholder, key) == nil
}

// TestEntryForNamesOneHost: a key found under a shared or wildcard entry
// is copied for the recorded host alone: another host Lemano pinned with
// another key must still refuse the found key.
func TestEntryForNamesOneHost(t *testing.T) {
	found, pinned := newKey(t, 1), newKey(t, 2)
	authorized := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(found)))
	for _, line := range []string{
		"web1.example.com,web2 " + authorized,
		"*.example.com " + authorized,
		"!bad.example.com,* " + authorized,
		knownhosts.HashHostname("web1.example.com") + " " + authorized,
	} {
		user := writeFile(t, line+"\n")
		ours := writeFile(t, knownhosts.Line([]string{"web2"}, pinned)+"\n"+knownhosts.Line([]string{"other.example.com"}, pinned)+"\n")
		if notes := seedKeys([]string{"web1.example.com"}, []string{user}, ours); len(notes) != 0 {
			t.Errorf("%q: notes %v", line, notes)
		}
		if !accepts(t, ours, "web1.example.com", found) {
			t.Errorf("%q: the recorded host refuses its key", line)
		}
		for _, other := range []string{"web2", "other.example.com"} {
			if accepts(t, ours, other, found) {
				t.Errorf("%q: %s now accepts the key found for web1.example.com", line, other)
			}
		}
	}
}

// TestSeedKeysNeverAddsToAPinnedHost: a host Lemano has pinned keeps its
// key alone, whatever the user's files say.
func TestSeedKeysNeverAddsToAPinnedHost(t *testing.T) {
	theirs, ours := newKey(t, 1), newKey(t, 2)
	user := writeFile(t, knownhosts.Line([]string{"web1"}, theirs)+"\n")
	lemano := writeFile(t, knownhosts.Line([]string{"web1"}, ours)+"\n")
	seedKeys([]string{"web1"}, []string{user}, lemano)
	if accepts(t, lemano, "web1", theirs) {
		t.Error("a key of the user's file was added for a host Lemano had pinned")
	}
	if !accepts(t, lemano, "web1", ours) {
		t.Error("the pinned key is no longer accepted")
	}
}

// TestSeedKeysRevokedAndUnreadable: a revoked key is never copied, and a
// file that cannot be parsed gives nothing and a note; the host is then
// pinned on first sight.
func TestSeedKeysRevokedAndUnreadable(t *testing.T) {
	key := newKey(t, 1)
	authorized := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(key)))
	revoked := writeFile(t, "web1 "+authorized+"\n@revoked * "+authorized+"\n")
	lemano := filepath.Join(t.TempDir(), "known_hosts")
	notes := seedKeys([]string{"web1"}, []string{revoked}, lemano)
	if _, err := os.Stat(lemano); err == nil || len(notes) != 1 || !strings.Contains(notes[0], "revoked") {
		t.Errorf("revoked: notes %v, file written: %v", notes, err == nil)
	}
	broken := writeFile(t, "web1 ssh-ed25519 not-base64\n")
	notes = seedKeys([]string{"web1"}, []string{broken, filepath.Join(t.TempDir(), "missing")}, lemano)
	if _, err := os.Stat(lemano); err == nil || len(notes) != 1 || !strings.Contains(notes[0], "cannot be read") {
		t.Errorf("unparseable: notes %v, file written: %v", notes, err == nil)
	}
}

// TestSeedKeysPort: a host on another port is looked up and written as
// [host]:port.
func TestSeedKeysPort(t *testing.T) {
	key := newKey(t, 3)
	user := writeFile(t, knownhosts.Line([]string{"[web1]:2222"}, key)+"\n")
	lemano := filepath.Join(t.TempDir(), "known_hosts")
	seedKeys([]string{knownHostsName("web1", 2222)}, []string{user}, lemano)
	cb, err := knownhosts.New(lemano)
	if err != nil {
		t.Fatal(err)
	}
	if err := cb("web1:2222", placeholder, key); err != nil {
		t.Errorf("the key on port 2222 was not copied: %v", err)
	}
}

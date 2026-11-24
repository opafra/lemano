// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// TestUnknownHostKeyRefused checks that a host whose key is not
// pinned is refused without --accept-new-host-key, with exit code
// 4 and the key's fingerprint, and nothing is pinned or recorded.
func TestUnknownHostKeyRefused(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-12")
	lease(t, h.name)
	e := newEnv(t)
	e.initStore()
	e.addHost(h)

	res := e.discover(4, h.name)
	if res.Error == nil || res.Error.Reason != "HostKeyUnknown" || res.Error.HostKey == nil {
		t.Fatalf("error = %+v, want reason HostKeyUnknown with the key the host presented", res.Error)
	}
	fingerprint := res.Error.HostKey.Fingerprint
	if !strings.HasPrefix(fingerprint, "SHA256:") {
		t.Errorf("fingerprint = %q, want the SHA256: form", fingerprint)
	}
	if res.Generation != nil {
		t.Errorf("a refused host key still wrote generation %d", *res.Generation)
	}
	if _, err := os.Stat(e.knownHostsPath()); err == nil {
		t.Errorf("a refused host key was pinned anyway:\n%s", readFile(t, e.knownHostsPath()))
	}

	// The human form shows the fingerprint, and says what to do about it.
	human := e.expect(4, "discover", h.name, "-f", e.targetsDir)
	if !strings.Contains(human.Stderr, fingerprint) || !strings.Contains(human.Stderr, "--accept-new-host-key") {
		t.Errorf("stderr should show %s and name --accept-new-host-key:\n%s", fingerprint, human.Stderr)
	}

	// Accepting it pins that same key.
	ok := e.discover(0, h.name, "--accept-new-host-key")
	if ok.HostKey == nil || ok.HostKey.Fingerprint != fingerprint || !ok.HostKey.NewlyPinned {
		t.Errorf("accepted key = %+v, want %s newly pinned", ok.HostKey, fingerprint)
	}
}

// TestChangedHostKeyRefused checks that a host that presents another
// key than the pinned one is refused with exit code 4, even with
// --accept-new-host-key, and that the operator re-pins it with the
// exact fingerprint.
func TestChangedHostKeyRefused(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-13")
	lease(t, h.name)
	b := firstPass(t, h)
	e := b.env(t)
	hostFP := b.first.HostKey.Fingerprint

	// Pin another key for the host, as if its own had changed since.
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate a key: %v", err)
	}
	planted, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("public key: %v", err)
	}
	line := knownhosts.Line([]string{h.conn.Address()}, planted) + "\n"
	if err := os.WriteFile(e.knownHostsPath(), []byte(line), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}
	plantedFingerprint := gossh.FingerprintSHA256(planted)

	for _, flags := range [][]string{nil, {"--accept-new-host-key"}} {
		res := e.discover(4, h.name, flags...)
		if res.Error == nil || res.Error.Reason != "HostKeyChanged" || res.Error.HostKey == nil {
			t.Fatalf("flags %v: error = %+v, want reason HostKeyChanged", flags, res.Error)
		}
		if res.Error.HostKey.Fingerprint != hostFP {
			t.Errorf("flags %v: presented key = %s, want the host's own %s", flags, res.Error.HostKey.Fingerprint, hostFP)
		}
		if len(res.Error.PinnedKeys) != 1 || res.Error.PinnedKeys[0].Fingerprint != plantedFingerprint {
			t.Errorf("flags %v: pinned keys = %+v, want only %s", flags, res.Error.PinnedKeys, plantedFingerprint)
		}
	}
	if got := readFile(t, e.knownHostsPath()); got != line {
		t.Errorf("a refused connection changed known_hosts:\n%s", got)
	}
	if !e.target(h.name).Status.hasCondition("HostKeyChanged") {
		t.Errorf("the target should carry a HostKeyChanged condition after the refusals")
	}

	// The human form names both fingerprints and the command to re-pin.
	human := e.expect(4, "discover", h.name, "-f", e.targetsDir)
	rekey := "lemano target rekey " + h.name + " --fingerprint " + hostFP
	for _, want := range []string{hostFP, plantedFingerprint, rekey} {
		if !strings.Contains(human.Stderr, want) {
			t.Errorf("stderr should contain %q:\n%s", want, human.Stderr)
		}
	}

	// A fingerprint that is not the host's is refused, and nothing changes.
	e.expect(4, "target", "rekey", h.name, "--fingerprint", plantedFingerprint)
	if got := readFile(t, e.knownHostsPath()); got != line {
		t.Errorf("a refused rekey changed known_hosts:\n%s", got)
	}

	// The host's own fingerprint re-pins it, and discover works again.
	e.expect(0, "target", "rekey", h.name, "--fingerprint", hostFP)
	if e.target(h.name).Status.hasCondition("HostKeyChanged") {
		t.Errorf("rekey should clear the HostKeyChanged condition")
	}
	again := e.discover(0, h.name)
	if again.Result != "unchanged" || again.HostKey == nil || again.HostKey.Fingerprint != hostFP {
		t.Errorf("discover after the rekey: result = %q, host key = %+v; want unchanged with %s", again.Result, again.HostKey, hostFP)
	}
}

// TestExpectedHostKey checks spec.connector.hostKey: a host that presents
// another key than the one named is refused before anything is read or
// pinned (exit 4, both fingerprints), the right key connects on the first
// run without --accept-new-host-key and is pinned, and a pinned key that
// the setting does not name is refused.
func TestExpectedHostKey(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-12")
	lease(t, h.name)

	// The host's own key, learned in a home of its own.
	probe := newEnv(t)
	probe.initStore()
	probe.addHost(h)
	hostFP := probe.discover(0, h.name, "--accept-new-host-key").HostKey.Fingerprint

	sum := sha256.Sum256([]byte("not the host's key"))
	wrongFP := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])

	e := newEnv(t)
	e.initStore()
	spec := specOf(h)
	spec.hostKeys = []string{wrongFP}
	e.writeTarget(spec)

	res := e.discover(4, h.name)
	if res.Error == nil || res.Error.Reason != "HostKeyUnexpected" || res.Error.HostKey == nil || res.Error.HostKey.Fingerprint != hostFP {
		t.Fatalf("error = %+v, want reason HostKeyUnexpected with the key the host presented", res.Error)
	}
	if res.Generation != nil {
		t.Errorf("a refused host key still wrote generation %d", *res.Generation)
	}
	if _, err := os.Stat(e.knownHostsPath()); err == nil {
		t.Errorf("a refused host key was pinned anyway:\n%s", readFile(t, e.knownHostsPath()))
	}
	// accept-new does not override the setting, and the message shows both.
	human := e.expect(4, "discover", h.name, "-f", e.targetsDir, "--accept-new-host-key")
	for _, want := range []string{hostFP, wrongFP} {
		if !strings.Contains(human.Stderr, want) {
			t.Errorf("stderr should contain %q:\n%s", want, human.Stderr)
		}
	}
	if _, err := os.Stat(e.knownHostsPath()); err == nil {
		t.Error("--accept-new-host-key pinned a key the setting does not name")
	}

	// The right key, alongside another, connects and is pinned, with no flag.
	spec.hostKeys = []string{wrongFP, hostFP}
	e.writeTarget(spec)
	ok := e.discover(0, h.name)
	if ok.HostKey == nil || ok.HostKey.Fingerprint != hostFP || !ok.HostKey.NewlyPinned {
		t.Errorf("accepted key = %+v, want %s newly pinned", ok.HostKey, hostFP)
	}

	// A pinned key the setting does not name is refused, though the host
	// presents it.
	spec.hostKeys = []string{wrongFP}
	e.writeTarget(spec)
	res = e.discover(4, h.name)
	if res.Error == nil || res.Error.Reason != "HostKeyUnexpected" || len(res.Error.PinnedKeys) != 1 || res.Error.PinnedKeys[0].Fingerprint != hostFP {
		t.Fatalf("error = %+v, want HostKeyUnexpected naming the pinned key", res.Error)
	}
}

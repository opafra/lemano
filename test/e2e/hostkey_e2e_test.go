// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// TestUnknownHostKeyRefused is the first half of acceptance item 12: a host
// whose key is not pinned is refused without --accept-new-host-key, with
// exit code 4 and the key's fingerprint, and nothing is pinned or recorded.
func TestUnknownHostKeyRefused(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-12")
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

// TestChangedHostKeyRefused is the second half of acceptance item 12, and
// the way back: a host that presents another key than the pinned one is
// refused with exit code 4, even with --accept-new-host-key, and the
// operator re-pins it with the exact fingerprint.
func TestChangedHostKeyRefused(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-13")
	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	first := e.discover(0, h.name, "--accept-new-host-key")
	hostFP := first.HostKey.Fingerprint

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

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package integration

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/opafra/lemano/internal/connector"
)

// TestHostKeyPinning is acceptance item 12 and the pinning half of item 9
// on every host: an unknown key is refused with its fingerprint; with
// accept-new it is pinned on first contact; the pinned key then works
// without the flag; a different key is refused, flag or not.
func TestHostKeyPinning(t *testing.T) {
	forEachHost(t, func(t *testing.T, h labHost) {
		kh := knownHostsPath(t)

		// Unknown key, no flag: refused, and nothing is pinned.
		_, err := newConnector(t, kh, false).Open(t.Context(), h.target)
		var unknown *connector.UnknownHostKeyError
		if !errors.Is(err, connector.ErrHostKeyUnknown) || !errors.As(err, &unknown) {
			t.Fatalf("unknown host key without the flag: err = %v, want %v", err, connector.ErrHostKeyUnknown)
		}
		fingerprint := unknown.Presented.Fingerprint
		if !strings.HasPrefix(fingerprint, "SHA256:") || !strings.Contains(err.Error(), fingerprint) {
			t.Errorf("the refusal must show the key's SHA256 fingerprint; got %q in %q", fingerprint, err)
		}
		if _, err := os.Stat(kh); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a refused key was pinned anyway (stat: %v)", err)
		}

		// First contact with the flag: pinned.
		first, err := newConnector(t, kh, true).Open(t.Context(), h.target)
		if err != nil {
			t.Fatalf("open with accept-new: %v", err)
		}
		_ = first.Close()
		if !first.HostKey().NewlyPinned || first.HostKey().Fingerprint != fingerprint {
			t.Errorf("accept-new: host key = %+v, want %s newly pinned", first.HostKey(), fingerprint)
		}

		// The pinned key works without the flag, and is not "new" again.
		second, err := newConnector(t, kh, false).Open(t.Context(), h.target)
		if err != nil {
			t.Fatalf("second connection with the pinned key: %v", err)
		}
		_ = second.Close()
		if second.HostKey().NewlyPinned || second.HostKey().Fingerprint != fingerprint {
			t.Errorf("second connection: host key = %+v, want %s already pinned", second.HostKey(), fingerprint)
		}
	})
}

// TestChangedHostKeyRefused plants another key for each host in the known
// hosts file: the connector must refuse the host even with accept-new, name
// both fingerprints, and leave the file as it was.
func TestChangedHostKeyRefused(t *testing.T) {
	forEachHost(t, func(t *testing.T, h labHost) {
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		planted, err := gossh.NewPublicKey(pub)
		if err != nil {
			t.Fatalf("public key: %v", err)
		}
		kh := knownHostsPath(t)
		line := knownhosts.Line([]string{h.target.Address()}, planted) + "\n"
		if err := os.WriteFile(kh, []byte(line), 0o600); err != nil {
			t.Fatalf("write known hosts: %v", err)
		}

		for _, acceptNew := range []bool{false, true} {
			_, err = newConnector(t, kh, acceptNew).Open(t.Context(), h.target)
			var changed *connector.ChangedHostKeyError
			if !errors.Is(err, connector.ErrHostKeyChanged) || !errors.As(err, &changed) {
				t.Fatalf("accept-new = %v: err = %v, want %v", acceptNew, err, connector.ErrHostKeyChanged)
			}
			plantedFingerprint := gossh.FingerprintSHA256(planted)
			if len(changed.Pinned) != 1 || changed.Pinned[0].Fingerprint != plantedFingerprint {
				t.Errorf("pinned keys in the error = %+v, want only %s", changed.Pinned, plantedFingerprint)
			}
			if changed.Presented.Fingerprint == "" || changed.Presented.Fingerprint == plantedFingerprint {
				t.Errorf("presented key in the error = %+v, want the host's own key", changed.Presented)
			}
		}
		after, err := os.ReadFile(kh) //nolint:gosec // a file in the test's own temporary folder
		if err != nil {
			t.Fatalf("read known hosts: %v", err)
		}
		if !bytes.Equal(after, []byte(line)) {
			t.Errorf("a refused connection changed the known hosts file")
		}
	})
}

// TestHostKeyRotationRefused changes a real host's SSH keys, as a
// reinstalled or impersonated server would, and checks that the key pinned
// before is no longer accepted, even with accept-new.
func TestHostKeyRotationRefused(t *testing.T) {
	var h labHost
	for _, candidate := range labHosts(t) {
		if candidate.name == "debian-12" {
			h = candidate
		}
	}
	if h.name == "" {
		t.Skip("needs the debian-12 lab host")
	}
	kh := knownHostsPath(t)

	s, err := newConnector(t, kh, true).Open(t.Context(), h.target)
	if err != nil {
		t.Fatalf("pin the host key: %v", err)
	}
	pinned := s.HostKey()

	// New keys, then a reload: sshd reads its host keys again on SIGHUP and
	// leaves the running sessions alone.
	_, res := runScript(t, s, `set -e
rm -f /etc/ssh/ssh_host_*
ssh-keygen -A
systemctl reload ssh.service
`, connector.SudoRequired)
	_ = s.Close()
	if res.ExitStatus != 0 {
		t.Fatalf("rotate the host keys: exit status %d; stderr: %q", res.ExitStatus, res.Stderr)
	}

	// The reload is asynchronous. Until it has happened, sshd still presents
	// the old key and the connection is accepted; while sshd re-executes
	// itself it refuses connections for a moment. Wait for the answer that
	// matters.
	var changed *connector.ChangedHostKeyError
	deadline := time.Now().Add(15 * time.Second)
	for {
		var next connector.Session
		next, err = newConnector(t, kh, true).Open(t.Context(), h.target)
		if err == nil {
			_ = next.Close()
		}
		if (err != nil && !errors.Is(err, connector.ErrUnreachable)) || time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if !errors.Is(err, connector.ErrHostKeyChanged) || !errors.As(err, &changed) {
		t.Fatalf("after the rotation: err = %v, want %v", err, connector.ErrHostKeyChanged)
	}
	if len(changed.Pinned) != 1 || changed.Pinned[0].Fingerprint != pinned.Fingerprint {
		t.Errorf("pinned keys in the error = %+v, want %s", changed.Pinned, pinned.Fingerprint)
	}
	if changed.Presented.Fingerprint == pinned.Fingerprint {
		t.Errorf("presented key is still the pinned one")
	}
	for _, fp := range []string{pinned.Fingerprint, changed.Presented.Fingerprint} {
		if !strings.Contains(err.Error(), fp) {
			t.Errorf("the refusal does not show %s: %q", fp, err)
		}
	}
}

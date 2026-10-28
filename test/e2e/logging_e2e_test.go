// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"os"
	"strings"
	"testing"
)

// privateKeyMarkers appear in every PEM or OpenSSH private key.
var privateKeyMarkers = []string{"PRIVATE KEY", "-----BEGIN", "-----END"}

// keySecrets turns a private key file into the values to look for: the
// markers of the format, and each line of its body (a line of the body is
// enough to give the key away, and a whole key is never printed in pieces
// by accident).
func keySecrets(t *testing.T, label, pem string) secrets {
	t.Helper()
	s := secrets{}
	for _, m := range privateKeyMarkers {
		s[label+" marker "+m] = m
	}
	n := 0
	for line := range strings.SplitSeq(pem, "\n") {
		line = strings.TrimSpace(line)
		if len(line) < 20 || strings.HasPrefix(line, "-----") {
			continue
		}
		n++
		s[label+" body line "+itoa(n)] = line
	}
	if n == 0 {
		t.Fatalf("%s has no key body to look for", label)
	}
	return s
}

// debugSession runs the commands of a normal working session, every one
// with debug logging, in the way that exercises the most code: a first and a
// second pass, a refused host key, an unreachable target, and the commands
// that read the history back.
func debugSession(t *testing.T, e *env, h labHost) {
	t.Helper()
	debug := []string{"--log-level", "debug"}
	e.expect(0, "init")
	e.addHost(h)
	e.expect(0, append([]string{"discover", h.name, "-f", e.targetsDir, "--accept-new-host-key"}, debug...)...)
	e.expect(0, append([]string{"discover", h.name, "-f", e.targetsDir}, debug...)...)
	e.expect(0, append([]string{"get", "target", h.name, "-o", "yaml"}, debug...)...)
	e.expect(0, append([]string{"history", h.name, "--passes"}, debug...)...)
	e.expect(0, append([]string{"verify", h.name}, debug...)...)

	// A refused host key: forget the pinned key, then connect without the flag.
	if err := os.Remove(e.knownHostsPath()); err != nil {
		t.Fatalf("forget the pinned host key: %v", err)
	}
	e.expect(4, append([]string{"discover", h.name, "-f", e.targetsDir}, debug...)...)

	// An unreachable target.
	host, port := closedPort(t)
	e.writeTarget(targetSpec{name: "gone", host: host, port: port, credential: specOf(h).credential})
	e.expect(3, append([]string{"discover", "gone", "-f", e.targetsDir}, debug...)...)

	if !strings.Contains(e.allOutput(), "level=DEBUG") {
		t.Fatalf("no debug line was logged, so the test would find nothing wrong with any log")
	}
}

// TestDebugLogsKeepSecrets is acceptance item 21: with debug logging, no
// run prints a private key, the store's key file, or a passphrase, and none
// of them is written into the store.
func TestDebugLogsKeepSecrets(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-12")
	labKey := readFile(t, credentialPath(t, h.conn.Credential))

	t.Run("key file", func(t *testing.T) {
		t.Parallel()
		lease(t, h.name)
		e := newEnv(t)
		debugSession(t, e, h)

		s := keySecrets(t, "the SSH private key", labKey)
		s["the store's key file line"] = strings.TrimSpace(readFile(t, e.keyPath()))
		e.scanOutput(s)
		// The key file holds the store's key on purpose, so it is the one file
		// not looked at; the store and the known_hosts file are.
		e.scanFiles(s, []string{e.keyPath()}, e.configHome, e.dataHome)
	})

	t.Run("passphrase and key in the environment", func(t *testing.T) {
		t.Parallel()
		lease(t, h.name)
		e := newEnv(t)
		passphrase := randomHex(t, 16)
		e.setenv("LEMANO_PASSPHRASE", passphrase)
		e.setenv("E2E_SSH_KEY", labKey)
		host := h
		host.conn.Credential = "env:E2E_SSH_KEY"
		debugSession(t, e, host)

		s := keySecrets(t, "the SSH private key", labKey)
		s["the passphrase"] = passphrase
		e.scanOutput(s)
		e.scanFiles(s, nil, e.configHome, e.dataHome)
		if _, err := os.Stat(e.keyPath()); err == nil {
			t.Errorf("a key file was written although the store is sealed by a passphrase")
		}
	})
}

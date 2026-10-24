// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build integration

package integration

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// TestLoginRefusals checks that a lab host accepts the lab's key for the
// lemano account and nothing else: not root with the same key, not lemano
// with another key. (Passwords cannot be offered by the connector at all;
// TestSSHDSettings checks they are off in sshd.)
func TestLoginRefusals(t *testing.T) {
	forEachHost(t, func(t *testing.T, h labHost) {
		root := h.target
		root.User = "root"
		_, err := newConnector(t, knownHostsPath(t), true).Open(t.Context(), root)
		if !errors.Is(err, connector.ErrAuth) {
			t.Errorf("root with the lab key: err = %v, want %v", err, connector.ErrAuth)
		}

		_, other, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		block, err := gossh.MarshalPrivateKey(other, "")
		if err != nil {
			t.Fatalf("marshal key: %v", err)
		}
		path := filepath.Join(t.TempDir(), "other")
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatalf("write key: %v", err)
		}
		wrong := h.target
		wrong.Credential = connector.Credential{Kind: connector.CredentialFile, Value: path}.String()
		_, err = newConnector(t, knownHostsPath(t), true).Open(t.Context(), wrong)
		if !errors.Is(err, connector.ErrAuth) {
			t.Errorf("lemano with another key: err = %v, want %v", err, connector.ErrAuth)
		}
	})
}

// TestSSHDSettings reads sshd's effective configuration on the hosts where
// lemano has sudo, and checks the hardening of the lab image: key-only
// login for one account, no root login.
func TestSSHDSettings(t *testing.T) {
	forEachHost(t, func(t *testing.T, h labHost) {
		if want, ok := platforms[h.name]; ok && want.user != "root" {
			t.Skip("sshd -T needs root, and lemano has no sudo here")
		}
		s := openSession(t, newConnector(t, knownHostsPath(t), true), h)
		out, res := runScript(t, s, "/usr/sbin/sshd -T\n", connector.SudoRequired)
		if res.ExitStatus != 0 {
			t.Fatalf("sshd -T: exit status %d; stderr: %q", res.ExitStatus, res.Stderr)
		}
		got := map[string]string{}
		for line := range strings.SplitSeq(out, "\n") {
			key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
			got[key] = value
		}
		for key, want := range map[string]string{
			"passwordauthentication":       "no",
			"kbdinteractiveauthentication": "no",
			"permitrootlogin":              "no",
			"permitemptypasswords":         "no",
			"pubkeyauthentication":         "yes",
			"authenticationmethods":        "publickey",
			"allowusers":                   "lemano",
		} {
			if got[key] != want {
				t.Errorf("sshd %s = %q, want %q", key, got[key], want)
			}
		}
	})
}

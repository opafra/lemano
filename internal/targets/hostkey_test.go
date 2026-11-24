// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	testHostKeyLine = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8g"
	testHostKeyFP   = "SHA256:mKqU+0K8OhKmA8bBQi9Rz0Q5l7/g160hIP+rJYSTNj4"
)

func TestParseHostKey(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	for _, tc := range []struct {
		name  string
		extra []string
		want  []string
	}{
		{"one key as a string", []string{"    hostKey: " + testHostKeyFP}, []string{testHostKeyFP}},
		{"a list", []string{"    hostKey:", "      - " + testHostKeyFP, "      - \"" + testHostKeyLine + " comment\""},
			[]string{testHostKeyFP, testHostKeyLine + " comment"}},
		{"none", nil, nil},
	} {
		got, err := Parse(file, []byte(connDoc(tc.extra...)))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !slices.Equal(got[0].Connector.HostKey, tc.want) {
			t.Errorf("%s: hostKey = %q, want %q", tc.name, got[0].Connector.HostKey, tc.want)
		}
		if c := got[0].ToConnector(); !slices.Equal(c.HostKeys, tc.want) {
			t.Errorf("%s: connector host keys = %q, want %q", tc.name, c.HostKeys, tc.want)
		}
	}
}

func TestParseHostKeyErrors(t *testing.T) {
	file := filepath.Join(t.TempDir(), "web.yaml")
	for _, tc := range []struct {
		name  string
		extra []string
		msg   string
	}{
		{"not a fingerprint", []string{"    hostKey: SHA256:abc"}, "SHA-256 fingerprint"},
		{"a certificate", []string{"    hostKey: ssh-ed25519-cert-v01@openssh.com AAAA"}, "certificate"},
		{"an empty list", []string{"    hostKey: []"}, "hostKey"},
		{"a number", []string{"    hostKey: 5"}, "hostKey"},
	} {
		_, err := Parse(file, []byte(connDoc(tc.extra...)))
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), "spec.connector.hostKey") || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: error %q lacks the path and %q", tc.name, err, tc.msg)
		}
	}
}

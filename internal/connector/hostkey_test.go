// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"slices"
	"strings"
	"testing"
)

// An ed25519 public key line and its SHA-256 fingerprint, as ssh-keygen -lf
// prints it.
const (
	testKeyLine        = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8g"
	testKeyFingerprint = "SHA256:mKqU+0K8OhKmA8bBQi9Rz0Q5l7/g160hIP+rJYSTNj4"
)

func TestParseHostKeys(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
		bad  string
	}{
		{name: "none", in: nil, want: nil},
		{name: "a fingerprint", in: []string{testKeyFingerprint}, want: []string{testKeyFingerprint}},
		{name: "a key line with a comment", in: []string{testKeyLine + " root@host"}, want: []string{testKeyFingerprint}},
		{name: "the same key twice", in: []string{testKeyLine, testKeyFingerprint}, want: []string{testKeyFingerprint}},
		{name: "padding around", in: []string{"  " + testKeyFingerprint + " "}, want: []string{testKeyFingerprint}},
		{name: "empty entry", in: []string{""}, bad: "is empty"},
		{name: "short fingerprint", in: []string{"SHA256:abc"}, bad: "not a SHA-256 fingerprint"},
		{name: "md5 form", in: []string{"MD5:00:11:22"}, bad: "neither"},
		{name: "not base64", in: []string{"ssh-ed25519 !!!"}, bad: "neither"},
		{name: "type does not match", in: []string{"ssh-rsa " + strings.Fields(testKeyLine)[1]}, bad: "type does not match"},
		{name: "a certificate", in: []string{"ssh-ed25519-cert-v01@openssh.com " + strings.Fields(testKeyLine)[1]}, bad: "certificate"},
		{name: "an authority marker", in: []string{"@cert-authority * " + testKeyLine}, bad: "certificate"},
		{name: "too many", in: slices.Repeat([]string{testKeyFingerprint}, MaxHostKeys+1), bad: "at most"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseHostKeys(tt.in)
			if tt.bad != "" {
				if err == nil || !strings.Contains(err.Error(), tt.bad) {
					t.Fatalf("ParseHostKeys error = %v, want it to say %q", err, tt.bad)
				}
				return
			}
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("ParseHostKeys = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

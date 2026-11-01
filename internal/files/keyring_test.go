// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import "testing"

func TestKeyringPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/etc/apt/keyrings/x.gpg":        true,
		"/etc/apt/trusted.gpg.d/x.gpg":   true,
		"/usr/share/keyrings/x.gpg":      true,
		"/usr/share/keyrings/":           false,
		"/usr/share/keyring/x.gpg":       false,
		"/usr/share/doc/x/key.gpg":       false,
		"/etc/ssh/ssh_host_ed25519_key":  false,
		"/etc/apt/sources.list.d/x.list": false,
	} {
		if got := KeyringPath(p); got != want {
			t.Errorf("KeyringPath(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestPublicKeyring(t *testing.T) {
	// Old format: public key (tag 6), user ID (13), signature (2).
	pub := []byte{0x99, 0x00, 0x02, 0xff, 0x00, 0xb4, 0x01, 'a', 0x88, 0x00 + 1, 0x00}
	// New format: public key, then a public subkey (tag 14, one octet length).
	newFmt := []byte{0xc6, 0x02, 0x04, 0x00, 0xcd, 0x01, 0x01}
	// Secret key (tag 5) and secret subkey (tag 7).
	secret := []byte{0x95, 0x00, 0x02, 0xff, 0x00}
	secretSub := append(append([]byte{}, pub...), 0x9c, 0x01, 0x00)
	for name, c := range map[string]struct {
		data []byte
		want bool
	}{
		"old format public":     {pub, true},
		"new format public":     {newFmt, true},
		"secret key":            {secret, false},
		"secret subkey after":   {secretSub, false},
		"empty":                 {nil, false},
		"text":                  {[]byte("hello"), false},
		"user id first":         {[]byte{0xb4, 0x01, 'a'}, false},
		"truncated":             {[]byte{0x99, 0x00, 0x09, 0x01}, false},
		"indeterminate length":  {[]byte{0x9b, 0x01}, false},
		"partial length":        {[]byte{0xc6, 0xe1, 0x00}, false},
		"binary not a keyring":  {[]byte{0x7f, 0x45, 0x4c, 0x46, 0x00}, false},
		"private tag new frmt":  {[]byte{0xc5, 0x01, 0x00}, false},
		"private subkey in new": {[]byte{0xc7, 0x01, 0x00}, false},
	} {
		if got := PublicKeyring(c.data); got != c.want {
			t.Errorf("%s: PublicKeyring = %v, want %v", name, got, c.want)
		}
	}
}

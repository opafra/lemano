// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// The checks in these fuzz targets hold in any process. Fuzz workers run
// each setup again with fresh random values (nonces, store keys), so a
// genuine input produced by another process differs byte for byte from
// this process's own and must still be accepted.

// FuzzOpen feeds arbitrary bytes to the sealed blob decoder. It must never
// panic, and whatever opens must be the content that was sealed: the keys
// are fixed, so only a forgery could open to anything else.
func FuzzOpen(f *testing.F) {
	r := testKeyring(f, testKey(2), testKey(1))
	content := []byte("PermitRootLogin no\n")
	id, sealed, err := r.Seal(content)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(sealed)
	f.Add([]byte{})
	f.Add([]byte{blobVersion1})
	f.Add(sealed[:headerSize])
	f.Add(sealed[:minSealedSize])
	f.Add(append([]byte{0x02}, sealed[1:]...))

	f.Fuzz(func(t *testing.T, data []byte) {
		plaintext, err := r.Open(id, data)
		if err == nil && !bytes.Equal(plaintext, content) {
			t.Fatalf("Open accepted %d bytes and returned content that was never sealed", len(data))
		}
		if err != nil && plaintext != nil {
			t.Fatal("Open returned data together with an error")
		}
		rewrapped, err := r.Rewrap(id, data)
		if err == nil {
			got, err := r.Open(id, rewrapped)
			if err != nil {
				t.Fatalf("a rewrapped blob does not open: %v", err)
			}
			if !bytes.Equal(got, content) {
				t.Fatal("a rewrapped blob opens to content that was never sealed")
			}
		}
	})
}

// FuzzOpenKeyring feeds arbitrary bytes to the sealed store-key decoder.
// It must never panic, and store keys that open must seal and open again
// to the same keys.
func FuzzOpenKeyring(f *testing.F) {
	ctx := context.Background()
	provider := staticProvider{key: testKey(1)}
	r, err := NewKeyring(ctx, staticProvider{key: testKey(1), meta: []byte("meta")})
	if err != nil {
		f.Fatal(err)
	}
	rotated, err := r.RotateWrappingKey()
	if err != nil {
		f.Fatal(err)
	}
	sealed := r.Sealed()
	f.Add(sealed)
	f.Add(rotated.Sealed())
	f.Add([]byte{})
	f.Add([]byte{storeKeysVersion1, 0xff, 0xff})
	f.Add(sealed[:minStoreKeysSize])

	f.Fuzz(func(t *testing.T, data []byte) {
		opened, err := OpenKeyring(ctx, data, provider, nil)
		if err != nil {
			if opened != nil {
				t.Fatal("OpenKeyring returned a keyring together with an error")
			}
			return
		}
		again, err := OpenKeyring(ctx, opened.Sealed(), provider, nil)
		if err != nil {
			t.Fatalf("store keys that opened do not open again: %v", err)
		}
		if again.KeyID() != opened.KeyID() || !again.Hash(data).Equal(opened.Hash(data)) {
			t.Fatal("store keys changed between two opens")
		}
	})
}

// FuzzDecodeKeyFile feeds arbitrary content to the key file parser. It
// must never panic, and a key that parses must encode to the same line.
func FuzzDecodeKeyFile(f *testing.F) {
	f.Add([]byte(sequentialKeyText))
	f.Add([]byte(strings.ToLower(sequentialKeyText)))
	f.Add([]byte("LEMANO-KEY-1\n"))
	f.Add(sequentialKey())
	f.Fuzz(func(t *testing.T, content []byte) {
		key, err := decodeKeyFile(content)
		if err != nil {
			if key != nil {
				t.Fatal("decodeKeyFile returned a key together with an error")
			}
			return
		}
		encoded, err := encodeKeyFile(key)
		if err != nil {
			t.Fatalf("a parsed key does not encode: %v", err)
		}
		line := strings.TrimSuffix(strings.TrimSuffix(string(content), "\n"), "\r")
		if strings.TrimSuffix(string(encoded), "\n") != strings.ToUpper(line) {
			t.Fatal("a parsed key encodes to another line")
		}
	})
}

// FuzzBech32Decode checks that decoding never panics and that whatever
// decodes encodes back to its lowercase form.
func FuzzBech32Decode(f *testing.F) {
	f.Add("a12uel5l")
	f.Add("abcdef1qpzry9x8gf2tvdw0s3jn54khce6mua7lmqqqxw")
	f.Add("?1ezyfcl")
	f.Add("1qzzfhee")
	f.Fuzz(func(t *testing.T, s string) {
		hrp, data, err := bech32Decode(s)
		if err != nil {
			return
		}
		got, err := bech32Encode(hrp, data)
		if err != nil {
			t.Fatalf("decoded parts do not encode: %v", err)
		}
		if got != strings.ToLower(s) {
			t.Fatalf("%q encodes back as %q", s, got)
		}
	})
}

// FuzzParseKeyedHash checks that parsing never panics and that whatever
// parses prints back to the same string.
func FuzzParseKeyedHash(f *testing.F) {
	f.Add("hmac-sha256:" + strings.Repeat("ab", 32))
	f.Add("")
	f.Add("hmac-sha256:")
	f.Fuzz(func(t *testing.T, s string) {
		h, err := ParseKeyedHash(s)
		if err == nil && h.String() != s {
			t.Fatalf("ParseKeyedHash(%q) prints back as %q", s, h.String())
		}
	})
}

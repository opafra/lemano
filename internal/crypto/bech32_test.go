// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
)

// TestBech32BIP173Valid decodes the valid strings listed in BIP 173 and
// checks that each encodes back to its lowercase form.
func TestBech32BIP173Valid(t *testing.T) {
	valid := []string{
		"A12UEL5L",
		"a12uel5l",
		"an83characterlonghumanreadablepartthatcontainsthenumber1andtheexcludedcharactersbio1tt5tgs",
		"abcdef1qpzry9x8gf2tvdw0s3jn54khce6mua7lmqqqxw",
		"11qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqc8247j",
		"split1checkupstagehandshakeupstreamerranterredcaperred2y9e3w",
		"?1ezyfcl",
		// Listed as invalid in BIP 173 only for its length; the length
		// limit is dropped here, as in age.
		"an84characterslonghumanreadablepartthatcontainsthenumber1andtheexcludedcharactersbio1569pvx",
	}
	for _, s := range valid {
		t.Run(s, func(t *testing.T) {
			hrp, data, err := bech32Decode(s)
			if err != nil {
				t.Fatalf("bech32Decode: %v", err)
			}
			got, err := bech32Encode(hrp, data)
			if err != nil {
				t.Fatalf("bech32Encode: %v", err)
			}
			if got != strings.ToLower(s) {
				t.Errorf("round trip = %q, want %q", got, strings.ToLower(s))
			}
		})
	}
}

// TestBech32BIP173Invalid checks the invalid strings listed in BIP 173,
// except the one rejected only for its length.
func TestBech32BIP173Invalid(t *testing.T) {
	invalid := []struct {
		s      string
		reason string
	}{
		{"\x20" + "1nwldj5", "HRP character out of range"},
		{"\x7f" + "1axkwrx", "HRP character out of range"},
		{"\x80" + "1eym55h", "HRP character out of range"},
		{"pzry9x0s0muk", "no separator character"},
		{"1pzry9x0s0muk", "empty HRP"},
		{"x1b4n0q5v", "invalid data character"},
		{"li1dgmt3", "too short checksum"},
		{"de1lg7wt" + "\xff", "invalid character in checksum"},
		{"A1G7SGD8", "checksum calculated with uppercase form of HRP"},
		{"10a06t8", "empty HRP"},
		{"1qzzfhee", "empty HRP"},
	}
	for _, tt := range invalid {
		t.Run(tt.reason, func(t *testing.T) {
			if _, _, err := bech32Decode(tt.s); !errors.Is(err, errBech32) {
				t.Errorf("bech32Decode(%q): err = %v, want a rejection (%s)", tt.s, err, tt.reason)
			}
		})
	}
}

// TestBech32AgeKey decodes the X25519 identity printed in the age
// specification, whose 32 bytes are all 0x42.
func TestBech32AgeKey(t *testing.T) {
	hrp, data, err := bech32Decode("AGE-SECRET-KEY-1GFPYYSJZGFPYYSJZGFPYYSJZGFPYYSJZGFPYYSJZGFPYYSJZGFPQ4EGAEX")
	if err != nil {
		t.Fatal(err)
	}
	key, err := convertBits(data, 5, 8, false)
	if err != nil {
		t.Fatal(err)
	}
	if hrp != "age-secret-key-" || !bytes.Equal(key, bytes.Repeat([]byte{0x42}, 32)) {
		t.Errorf("decoded %q, %x", hrp, key)
	}
}

// TestBech32SingleCharacterChange changes every character after the
// separator to every other character of the alphabet and expects each
// change to fail the checksum.
func TestBech32SingleCharacterChange(t *testing.T) {
	s := "abcdef1qpzry9x8gf2tvdw0s3jn54khce6mua7lmqqqxw"
	sep := strings.LastIndexByte(s, '1')
	for i := sep + 1; i < len(s); i++ {
		for _, c := range []byte(bech32Charset) {
			if c == s[i] {
				continue
			}
			changed := s[:i] + string(c) + s[i+1:]
			if _, _, err := bech32Decode(changed); !errors.Is(err, errBech32) {
				t.Fatalf("%q accepted", changed)
			}
		}
	}
}

func TestConvertBits(t *testing.T) {
	for n := range 70 {
		in := make([]byte, n)
		if _, err := rand.Read(in); err != nil {
			t.Fatal(err)
		}
		five, err := convertBits(in, 8, 5, true)
		if err != nil {
			t.Fatal(err)
		}
		back, err := convertBits(five, 5, 8, false)
		if err != nil {
			t.Fatalf("%d bytes: %v", n, err)
		}
		if !bytes.Equal(back, in) {
			t.Errorf("%d bytes: round trip differs", n)
		}
	}
	// Non-zero padding bits are rejected, as BIP 173 requires.
	if _, err := convertBits([]byte{31, 31}, 5, 8, false); !errors.Is(err, errBech32) {
		t.Errorf("non-zero padding: err = %v, want a rejection", err)
	}
	if _, err := convertBits([]byte{32}, 5, 8, false); !errors.Is(err, errBech32) {
		t.Errorf("value out of range: err = %v, want a rejection", err)
	}
}

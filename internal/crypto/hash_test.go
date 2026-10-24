// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestKeyedHashRFC4231 runs RFC 4231 test cases 1 and 2 (HMAC-SHA-256)
// through the keyed hash function.
func TestKeyedHashRFC4231(t *testing.T) {
	tests := []struct {
		name string
		key  []byte
		data []byte
		want string
	}{
		{
			name: "test case 1",
			key:  bytes.Repeat([]byte{0x0b}, 20),
			data: []byte("Hi There"),
			want: "b0344c61d8db38535ca8afceaf0bf12b881dc200c9833da726e9376c2e32cff7",
		},
		{
			name: "test case 2",
			key:  []byte("Jefe"),
			data: []byte("what do ya want for nothing?"),
			want: "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := keyedHash(tt.key, tt.data)
			if got.String() != "hmac-sha256:"+tt.want {
				t.Errorf("keyedHash = %s, want hmac-sha256:%s", got, tt.want)
			}
		})
	}
}

func TestKeyringHash(t *testing.T) {
	r1 := testKeyringWith(t, testKey(0xa1), testKey(1))
	r2 := testKeyringWith(t, testKey(0xa2), testKey(1))
	data := []byte("PasswordAuthentication no\n")
	if !r1.Hash(data).Equal(r1.Hash(data)) {
		t.Error("Hash is not deterministic")
	}
	if r1.Hash(data).Equal(r2.Hash(data)) {
		t.Error("two hash keys gave the same keyed hash")
	}
	if r1.Hash(data).Equal(r1.Hash([]byte("PasswordAuthentication yes\n"))) {
		t.Error("two contents gave the same keyed hash")
	}
	if !r1.Hash(data).Equal(keyedHash(testKey(0xa1), data)) {
		t.Error("Hash does not use the store's hash key")
	}
	// The wrapping key plays no part in keyed hashes.
	r3 := testKeyringWith(t, testKey(0xa1), testKey(2))
	if !r1.Hash(data).Equal(r3.Hash(data)) {
		t.Error("changing the wrapping key changed the keyed hash")
	}
}

func TestParseKeyedHash(t *testing.T) {
	valid := "hmac-sha256:" + strings.Repeat("0123456789abcdef", 4)
	h, err := ParseKeyedHash(valid)
	if err != nil {
		t.Fatalf("ParseKeyedHash(%q): %v", valid, err)
	}
	if h.String() != valid {
		t.Errorf("round trip = %q, want %q", h.String(), valid)
	}

	invalid := []struct {
		name string
		s    string
	}{
		{"empty", ""},
		{"no prefix", strings.Repeat("ab", 32)},
		{"plain sha256", "sha256:" + strings.Repeat("ab", 32)},
		{"uppercase hex", "hmac-sha256:" + strings.Repeat("AB", 32)},
		{"short", "hmac-sha256:" + strings.Repeat("ab", 31)},
		{"long", "hmac-sha256:" + strings.Repeat("ab", 33)},
		{"not hex", "hmac-sha256:" + strings.Repeat("zz", 32)},
		{"space", " hmac-sha256:" + strings.Repeat("ab", 32)},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseKeyedHash(tt.s); !errors.Is(err, ErrInvalidKeyedHash) {
				t.Errorf("err = %v, want ErrInvalidKeyedHash", err)
			}
		})
	}
}

func TestKeyedHashJSON(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	type record struct {
		Content KeyedHash `json:"content"`
	}
	in := record{Content: r.Hash([]byte("x"))}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"content":"hmac-sha256:` + hex.EncodeToString(in.Content[:]) + `"}`
	if string(b) != want {
		t.Errorf("json = %s, want %s", b, want)
	}
	var out record
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Content.Equal(in.Content) {
		t.Errorf("round trip = %s, want %s", out.Content, in.Content)
	}
	if err := json.Unmarshal([]byte(`{"content":"sha256:00"}`), &out); !errors.Is(err, ErrInvalidKeyedHash) {
		t.Errorf("bad hash in JSON: err = %v, want ErrInvalidKeyedHash", err)
	}
}

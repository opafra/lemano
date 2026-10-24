// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"
)

// testKey returns a key filled with b, so tests can name distinct keys
// without randomness.
func testKey(b byte) []byte {
	return bytes.Repeat([]byte{b}, KeySize)
}

// testHashKey is the hash key of keyrings built by testKeyring.
var testHashKey = testKey(0xee)

// testKeyring builds a keyring straight from store keys, without sealing
// them: current is the current wrapping key and old, if not nil, a
// previous one.
func testKeyring(t testing.TB, current, old []byte) *Keyring {
	t.Helper()
	wrap := [][]byte{current}
	if old != nil {
		wrap = append(wrap, old)
	}
	return testKeyringWith(t, testHashKey, wrap...)
}

func testKeyringWith(t testing.TB, hash []byte, wrap ...[]byte) *Keyring {
	t.Helper()
	keys := storeKeys{hash: bytes.Clone(hash)}
	for _, k := range wrap {
		wk, err := newWrapKey(bytes.Clone(k))
		if err != nil {
			t.Fatalf("newWrapKey: %v", err)
		}
		keys.wrap = append(keys.wrap, wk)
	}
	return &Keyring{keys: keys}
}

func TestSealOpenRoundTrip(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	large := make([]byte, 1<<20)
	if _, err := rand.Read(large); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name      string
		plaintext []byte
	}{
		{"empty", []byte{}},
		{"one byte", []byte{0x42}},
		{"text", []byte("root:$y$j9T$secret:19000:0:99999:7:::\n")},
		{"one MiB", large},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, sealed, err := r.Seal(tt.plaintext)
			if err != nil {
				t.Fatalf("Seal: %v", err)
			}
			if got, want := len(sealed), minSealedSize+len(tt.plaintext); got != want {
				t.Errorf("sealed length = %d, want %d", got, want)
			}
			if !id.Equal(r.Hash(tt.plaintext)) {
				t.Errorf("Seal id = %s, want the keyed hash %s", id, r.Hash(tt.plaintext))
			}
			if len(tt.plaintext) > 8 && bytes.Contains(sealed, tt.plaintext[:8]) {
				t.Error("sealed bytes contain the plaintext")
			}
			got, err := r.Open(id, sealed)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			if !bytes.Equal(got, tt.plaintext) {
				t.Errorf("Open returned %d bytes that differ from the %d sealed", len(got), len(tt.plaintext))
			}
		})
	}
}

func TestSealIsRandomized(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	id1, s1, err := r.Seal([]byte("same content"))
	if err != nil {
		t.Fatal(err)
	}
	id2, s2, err := r.Seal([]byte("same content"))
	if err != nil {
		t.Fatal(err)
	}
	if !id1.Equal(id2) {
		t.Errorf("same content gave ids %s and %s; deduplication needs one id", id1, id2)
	}
	if bytes.Equal(s1, s2) {
		t.Error("sealing the same content twice gave identical bytes; data keys or nonces repeat")
	}
}

func TestOpenWrongKey(t *testing.T) {
	sealer := testKeyring(t, testKey(1), nil)
	other := testKeyring(t, testKey(2), nil)
	id, sealed, err := sealer.Seal([]byte("content"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := other.Open(id, sealed)
	if !errors.Is(err, ErrWrongKey) {
		t.Errorf("Open with another key: err = %v, want ErrWrongKey", err)
	}
	if got != nil {
		t.Errorf("Open with another key returned %d bytes, want none", len(got))
	}
}

// TestOpenTamperedEveryByte flips one bit at every position of a sealed
// blob and checks that each change is caught.
func TestOpenTamperedEveryByte(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	id, sealed, err := r.Seal([]byte("PermitRootLogin no\n"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range sealed {
		var want error
		switch {
		case i == 0:
			want = ErrUnsupportedVersion
		case i < offKeyNonce:
			// The key ID no longer names a key the keyring holds.
			want = ErrWrongKey
		default:
			want = ErrAuthFailed
		}
		t.Run(fmt.Sprintf("byte %d", i), func(t *testing.T) {
			tampered := bytes.Clone(sealed)
			tampered[i] ^= 0x01
			got, err := r.Open(id, tampered)
			if !errors.Is(err, want) {
				t.Errorf("err = %v, want %v", err, want)
			}
			if got != nil {
				t.Errorf("returned %d bytes, want none", len(got))
			}
		})
	}
}

func TestOpenTruncated(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	id, sealed, err := r.Seal([]byte("some content to cut short"))
	if err != nil {
		t.Fatal(err)
	}
	for n := range len(sealed) {
		want := ErrAuthFailed
		if n < minSealedSize {
			want = ErrTruncated
		}
		got, err := r.Open(id, sealed[:n])
		if !errors.Is(err, want) {
			t.Errorf("Open(first %d of %d bytes): err = %v, want %v", n, len(sealed), err, want)
		}
		if got != nil {
			t.Errorf("Open(first %d bytes) returned data", n)
		}
	}
	if _, err := r.Open(id, nil); !errors.Is(err, ErrTruncated) {
		t.Errorf("Open(nil): err = %v, want ErrTruncated", err)
	}
}

func TestOpenUnsupportedVersion(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	id, sealed, err := r.Seal([]byte("content"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []byte{0x00, 0x02, 0xff} {
		t.Run(fmt.Sprintf("version %d", v), func(t *testing.T) {
			changed := bytes.Clone(sealed)
			changed[0] = v
			if _, err := r.Open(id, changed); !errors.Is(err, ErrUnsupportedVersion) {
				t.Errorf("err = %v, want ErrUnsupportedVersion", err)
			}
			// A short blob with an unknown version reports the version,
			// which says more than "truncated".
			if _, err := r.Open(id, changed[:1]); !errors.Is(err, ErrUnsupportedVersion) {
				t.Errorf("one byte: err = %v, want ErrUnsupportedVersion", err)
			}
		})
	}
}

// TestOpenSwappedIdentity checks that a blob cannot be served under
// another blob's keyed hash, in whole or in parts.
func TestOpenSwappedIdentity(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	idA, sealedA, err := r.Seal([]byte("content of file A"))
	if err != nil {
		t.Fatal(err)
	}
	idB, sealedB, err := r.Seal([]byte("content of file B"))
	if err != nil {
		t.Fatal(err)
	}
	spliced := append(bytes.Clone(sealedA[:headerSize]), sealedB[headerSize:]...)
	tests := []struct {
		name   string
		id     KeyedHash
		sealed []byte
	}{
		{"blob A under id B", idB, sealedA},
		{"blob B under id A", idA, sealedB},
		{"key of A with content of B, under id A", idA, spliced},
		{"key of A with content of B, under id B", idB, spliced},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := r.Open(tt.id, tt.sealed); !errors.Is(err, ErrAuthFailed) {
				t.Errorf("err = %v, want ErrAuthFailed", err)
			}
		})
	}
}

func TestSealedLayout(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	_, sealed, err := r.Seal([]byte("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if sealed[0] != blobVersion1 {
		t.Errorf("version byte = %#x, want %#x", sealed[0], blobVersion1)
	}
	if got := sealed[offKeyID:offKeyNonce]; !bytes.Equal(got, r.keys.wrap[0].id[:]) {
		t.Errorf("key ID bytes = %x, want %x", got, r.keys.wrap[0].id)
	}
	// 81 header bytes, 3 content bytes and a 16-byte tag.
	if len(sealed) != 100 {
		t.Errorf("sealed length = %d, want 100; the format changed", len(sealed))
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestSum(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		// Published SHA-256 test vectors (FIPS 180-4 examples).
		{"empty", "", "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"abc", "abc", "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"two blocks", "abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq",
			"sha256:248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1"},
		{"canonical JSON", `{"a":1}`, "sha256:015abd7f5cc57a2dd94b7590f04ad8084273905ee33ec5cebeae62276a97f862"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Sum([]byte(tt.in))
			if got.String() != tt.want {
				t.Errorf("Sum(%q) = %s, want %s", tt.in, got, tt.want)
			}
			if got.IsZero() {
				t.Error("IsZero is true for a real hash")
			}
		})
	}
	if got := Sum(nil); got != Sum([]byte{}) {
		t.Errorf("Sum(nil) = %s differs from Sum of empty", got)
	}
}

func TestSumOfTransformedRecord(t *testing.T) {
	// Two spellings of one record have one hash.
	a, err := Transform([]byte(`{"size": 61, "kind": "File"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Marshal(map[string]any{"kind": "File", "size": 61.0})
	if err != nil {
		t.Fatal(err)
	}
	if Sum(a) != Sum(b) {
		t.Errorf("hashes differ: %s and %s", Sum(a), Sum(b))
	}
}

const (
	hexA  = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	goodA = "sha256:" + hexA
)

func TestParseDigest(t *testing.T) {
	tests := []struct {
		name string
		in   string
		ok   bool
	}{
		{"valid", goodA, true},
		{"all zeros", "sha256:" + strings.Repeat("0", 64), true},
		{"all f", "sha256:" + strings.Repeat("f", 64), true},
		{"empty", "", false},
		{"prefix only", "sha256:", false},
		{"no prefix", hexA, false},
		{"other function", "sha512:" + hexA, false},
		{"prefix in upper case", "SHA256:" + hexA, false},
		{"upper-case hex", "sha256:" + strings.ToUpper(hexA), false},
		{"one upper-case digit", "sha256:B" + hexA[1:], false},
		{"one digit short", goodA[:len(goodA)-1], false},
		{"one digit long", goodA + "0", false},
		{"leading space", " " + goodA, false},
		{"trailing space", goodA + " ", false},
		{"trailing newline", goodA + "\n", false},
		{"non-hex character", "sha256:" + strings.Repeat("g", 64), false},
		{"hex digit replaced by a colon", "sha256:" + hexA[:63] + ":", false},
		{"0x prefix", "sha256:0x" + hexA[2:], false},
		{"non-ASCII digits", "sha256:" + strings.Repeat("٣", 32), false},
		{"quoted", `"` + goodA + `"`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseDigest(tt.in)
			if tt.ok {
				if err != nil {
					t.Fatalf("ParseDigest(%q): %v", tt.in, err)
				}
				if got.String() != tt.in {
					t.Errorf("round trip: got %q, want %q", got.String(), tt.in)
				}
				return
			}
			if !errors.Is(err, ErrInvalidDigest) {
				t.Errorf("ParseDigest(%q) error = %v, want %v", tt.in, err, ErrInvalidDigest)
			}
			if !got.IsZero() {
				t.Errorf("ParseDigest(%q) returned %s with an error", tt.in, got)
			}
		})
	}
}

func TestDigestErrorsDoNotQuoteInput(t *testing.T) {
	_, err := ParseDigest("sha256:hunter2-hunter2-hunter2")
	if err == nil || strings.Contains(err.Error(), "hunter") {
		t.Errorf("error = %v", err)
	}
}

func TestDigestJSON(t *testing.T) {
	d, err := ParseDigest(goodA)
	if err != nil {
		t.Fatal(err)
	}
	type doc struct {
		Hash   Digest            `json:"hash"`
		Ptr    *Digest           `json:"ptr"`
		Items  []Digest          `json:"items"`
		ByHash map[Digest]string `json:"byHash"`
	}
	in := doc{Hash: d, Ptr: &d, Items: []Digest{d, {}}, ByHash: map[Digest]string{d: "x"}}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	zero := "sha256:" + strings.Repeat("0", 64)
	want := `{"hash":"` + goodA + `","ptr":"` + goodA + `","items":["` + goodA + `","` + zero + `"],"byHash":{"` + goodA + `":"x"}}`
	if string(data) != want {
		t.Errorf("JSON\n got %s\nwant %s", data, want)
	}
	var out doc
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(in, out); diff != "" {
		t.Errorf("round trip mismatch (-want +got):\n%s", diff)
	}

	// The canonical form of a record holding digests is stable too.
	got, err := Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	wantCanonical := `{"byHash":{"` + goodA + `":"x"},"hash":"` + goodA + `","items":["` + goodA + `","` + zero + `"],"ptr":"` + goodA + `"}`
	if string(got) != wantCanonical {
		t.Errorf("canonical\n got %s\nwant %s", got, wantCanonical)
	}
}

func TestDigestUnmarshalRejects(t *testing.T) {
	bad := []string{
		`"` + strings.ToUpper(goodA) + `"`,
		`"sha256:abc"`,
		`""`,
		`"` + hexA + `"`,
	}
	for _, in := range bad {
		var d Digest
		d[0] = 1
		err := json.Unmarshal([]byte(in), &d)
		if !errors.Is(err, ErrInvalidDigest) {
			t.Errorf("Unmarshal(%s) error = %v, want %v", in, err, ErrInvalidDigest)
		}
		if d[0] != 1 {
			t.Errorf("Unmarshal(%s) changed the target to %s", in, d)
		}
	}
	// A number or object is not a digest either.
	var d Digest
	if err := json.Unmarshal([]byte(`123`), &d); err == nil {
		t.Error("Unmarshal of a number succeeded")
	}
}

func TestDigestComparable(t *testing.T) {
	a, b := Sum([]byte("a")), Sum([]byte("b"))
	if a == b || a != Sum([]byte("a")) {
		t.Error("digests do not compare as values")
	}
	var zero Digest
	if !zero.IsZero() {
		t.Error("zero Digest is not zero")
	}
	m := map[Digest]int{a: 1, b: 2}
	if m[Sum([]byte("a"))] != 1 {
		t.Error("digest is not usable as a map key")
	}
}

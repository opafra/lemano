// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"reflect"
	"testing"
	"unicode/utf8"
)

var sentinels = []error{
	ErrSyntax, ErrInvalidUTF8, ErrDuplicateKey, ErrNumber, ErrTooLarge, ErrTooDeep,
}

func isSentinel(err error) bool {
	for _, s := range sentinels {
		if errors.Is(err, s) {
			return true
		}
	}
	return false
}

func addTransformSeeds(f *testing.F) {
	f.Helper()
	fsys := os.DirFS("testdata/cyberphone/input")
	paths, err := fs.Glob(fsys, "*.json")
	if err != nil {
		f.Fatal(err)
	}
	for _, p := range paths {
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	for _, s := range []string{
		``, `null`, `[]`, `{}`, `"x"`, `-0`, `1E30`, `4.50`, `2e-3`, `333333333.33333329`,
		`{"b":1,"a":[true,false,null,1e21,1e-7]}`,
		`{"a":1,"a":2}`, `{"a":1,"a":2}`,
		"\"\xff\"", `"\ud800"`, "\"\x5cud83d\x5cude00\"", `"\u0000\u001f"`,
		`9007199254740993`, `9007199254740992`, `100000000000000000000`, `1e400`, `1e-400`,
		`[[[[[[[[[[1]]]]]]]]]]`, `{"a":{"b":{"c":[{"d":"e"}]}}}`,
		"\xef\xbb\xbf{}", `[1,]`, `{"a":}`, `01`, `1.`, `"\u00"`, `"\`,
	} {
		f.Add([]byte(s))
	}
}

// FuzzTransform checks that any input ends in a result or one of the
// package's errors, without a panic, and that a result is canonical: valid
// JSON of the same value as the input, and unchanged by a second pass.
func FuzzTransform(f *testing.F) {
	addTransformSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		out, err := Transform(data)
		if err != nil {
			if out != nil {
				t.Fatalf("Transform returned %q with error %v", out, err)
			}
			if !isSentinel(err) {
				t.Fatalf("Transform error %v is not one of the package's errors", err)
			}
			return
		}
		if !utf8.Valid(out) || !json.Valid(out) {
			t.Fatalf("output %q is not valid JSON text", out)
		}
		if !json.Valid(data) {
			t.Fatalf("Transform accepted %q, which encoding/json rejects", data)
		}
		again, err := Transform(out)
		if err != nil {
			t.Fatalf("Transform of its own output %q: %v", out, err)
		}
		if !bytes.Equal(again, out) {
			t.Fatalf("not idempotent: %q became %q", out, again)
		}
		// The canonical text must mean what the input meant.
		var want, got any
		if err := json.Unmarshal(data, &want); err != nil {
			t.Fatalf("encoding/json rejects the input: %v", err)
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("encoding/json rejects the output: %v", err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("value changed: input %q, output %q", data, out)
		}
	})
}

// FuzzMarshal checks that a Go value either is refused for one of the
// documented reasons or comes back unchanged through its canonical text.
func FuzzMarshal(f *testing.F) {
	f.Add("", int64(0), 0.0)
	f.Add("a\xffb", int64(1), 1.5)
	f.Add("\xe2\x80\xa8<&>\x00\U0001F600", int64(MaxSafeInteger), math.Copysign(0, -1))
	f.Add("x", int64(MaxSafeInteger+1), 1e21)
	f.Add("x", int64(math.MinInt64), math.SmallestNonzeroFloat64)
	type value struct {
		S string            `json:"s"`
		N int64             `json:"n"`
		F float64           `json:"f"`
		M map[string]string `json:"m"`
	}
	f.Fuzz(func(t *testing.T, s string, n int64, fl float64) {
		if math.IsNaN(fl) || math.IsInf(fl, 0) {
			t.Skip()
		}
		in := value{S: s, N: n, F: fl, M: map[string]string{s: s}}
		out, err := Marshal(in)
		wantInvalid := !utf8.ValidString(s)
		wantUnsafe := n > MaxSafeInteger || n < -MaxSafeInteger
		switch {
		case wantInvalid:
			if !errors.Is(err, ErrInvalidUTF8) {
				t.Fatalf("invalid UTF-8 %q: error = %v", s, err)
			}
			return
		case wantUnsafe:
			if !errors.Is(err, ErrNumber) {
				t.Fatalf("unsafe integer %d: error = %v", n, err)
			}
			return
		case err != nil:
			t.Fatalf("Marshal(%q, %d, %v): %v", s, n, fl, err)
		}
		var back value
		if err := json.Unmarshal(out, &back); err != nil {
			t.Fatalf("output %q does not decode: %v", out, err)
		}
		if back.S != s || back.N != n || back.F != fl || back.M[s] != s {
			t.Fatalf("round trip changed the value: %q became %+v", out, back)
		}
		again, err := Transform(out)
		if err != nil || !bytes.Equal(again, out) {
			t.Fatalf("output %q is not canonical: %q, %v", out, again, err)
		}
	})
}

// FuzzParseDigest checks that ParseDigest accepts exactly the text that
// String produces.
func FuzzParseDigest(f *testing.F) {
	f.Add(goodA)
	f.Add("sha256:")
	f.Add("")
	f.Add("sha256:" + "ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789")
	f.Fuzz(func(t *testing.T, s string) {
		d, err := ParseDigest(s)
		if err != nil {
			if !errors.Is(err, ErrInvalidDigest) || !d.IsZero() {
				t.Fatalf("ParseDigest(%q) = %s, %v", s, d, err)
			}
			return
		}
		if d.String() != s {
			t.Fatalf("ParseDigest(%q) then String gave %q", s, d.String())
		}
		text, err := d.MarshalText()
		if err != nil || string(text) != s {
			t.Fatalf("MarshalText = %q, %v", text, err)
		}
	})
}

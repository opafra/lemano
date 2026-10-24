// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"
)

type record struct {
	Kind   string            `json:"kind"`
	ID     string            `json:"id"`
	Size   int64             `json:"size"`
	Mode   string            `json:"mode,omitempty"`
	Tags   []string          `json:"tags"`
	Labels map[string]string `json:"labels,omitempty"`
	Ref    *ref              `json:"ref,omitempty"`
	Skip   string            `json:"-"`
	hidden string
}

type ref struct {
	Hash Digest `json:"hash"`
}

type embedded struct {
	Name string `json:"name"`
}

type withEmbedded struct {
	embedded
	Count uint32 `json:"count"`
}

func TestMarshal(t *testing.T) {
	var digest Digest
	digest[0], digest[31] = 0xab, 0xcd
	const digestText = "sha256:ab000000000000000000000000000000000000000000000000000000000000cd"
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"struct", record{Kind: "File", ID: "/etc/hosts", Size: 61, Tags: []string{"b", "a"}},
			`{"id":"/etc/hosts","kind":"File","size":61,"tags":["b","a"]}`},
		{"struct with every field", record{
			Kind: "File", ID: "/x", Size: 1, Mode: "0644", Tags: []string{},
			Labels: map[string]string{"z": "1", "a": "2"}, Ref: &ref{Hash: digest}, Skip: "ignored", hidden: "ignored",
		}, `{"id":"/x","kind":"File","labels":{"a":"2","z":"1"},"mode":"0644","ref":{"hash":"` + digestText + `"},"size":1,"tags":[]}`},
		{"nil slice is null", record{Kind: "k", ID: "i"}, `{"id":"i","kind":"k","size":0,"tags":null}`},
		{"map", map[string]int{"b": 2, "a": 1, "c": 3}, `{"a":1,"b":2,"c":3}`},
		{"map with integer keys", map[int]string{10: "x", 9: "y"}, `{"10":"x","9":"y"}`},
		{"digest as a map key", map[Digest]int{digest: 1}, `{"` + digestText + `":1}`},
		{"embedded struct", withEmbedded{embedded: embedded{Name: "n"}, Count: 7}, `{"count":7,"name":"n"}`},
		{"HTML characters are plain", map[string]string{"k": "<a href=\"x\">&</a>"}, `{"k":"<a href=\"x\">&</a>"}`},
		{"non-ASCII stays literal", "é€\U0001F600", "\"é€\U0001F600\""},
		{"float", []float64{4.5, 1e21, 1e-7, 100, 0.1}, `[4.5,1e+21,1e-7,100,0.1]`},
		{"float32", []float32{0.1}, `[0.1]`},
		{"negative zero", math.Copysign(0, -1), `0`},
		{"safe integers", []int64{MaxSafeInteger, -MaxSafeInteger, 0}, `[9007199254740991,-9007199254740991,0]`},
		{"unsigned integer", uint64(MaxSafeInteger), `9007199254740991`},
		{"bytes are base64", []byte{0xff, 0xfe}, `"//4="`},
		{"time", time.Date(2026, 11, 4, 9, 12, 31, 0, time.UTC), `"2026-11-04T09:12:31Z"`},
		{"raw message", json.RawMessage(` {"b":1, "a":2} `), `{"a":2,"b":1}`},
		{"json.Number", json.Number("4.50"), `4.5`},
		{"any holding a struct", any(record{Kind: "k", ID: "i", Tags: []string{}}), `{"id":"i","kind":"k","size":0,"tags":[]}`},
		{"nil", nil, `null`},
		{"nil pointer", (*record)(nil), `null`},
		{"ignored field with invalid UTF-8", record{Kind: "k", ID: "i", Tags: []string{}, Skip: "\xff", hidden: "\xff"},
			`{"id":"i","kind":"k","size":0,"tags":[]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Marshal(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestMarshalRejects(t *testing.T) {
	cyclic := &node{}
	cyclic.Next = cyclic
	deepSlice := any("x")
	for range MaxDepth + 2 {
		deepSlice = []any{deepSlice}
	}
	tests := []struct {
		name string
		in   any
		want error
	}{
		{"invalid UTF-8 string", "a\xffb", ErrInvalidUTF8},
		{"invalid UTF-8 in a struct field", record{ID: "\xc3", Tags: []string{}}, ErrInvalidUTF8},
		{"invalid UTF-8 in a slice", []string{"ok", "\xff"}, ErrInvalidUTF8},
		{"invalid UTF-8 in a map value", map[string]string{"k": "\xff"}, ErrInvalidUTF8},
		{"invalid UTF-8 in a map key", map[string]int{"\xff": 1}, ErrInvalidUTF8},
		{"invalid UTF-8 behind a pointer", &record{Ref: nil, Labels: map[string]string{"a": "\xff"}}, ErrInvalidUTF8},
		{"invalid UTF-8 inside an interface", []any{1, map[string]any{"a": []any{"\xff"}}}, ErrInvalidUTF8},
		{"invalid UTF-8 in an embedded struct", withEmbedded{embedded: embedded{Name: "\xff"}}, ErrInvalidUTF8},
		{"integer above 2^53-1", int64(MaxSafeInteger + 1), ErrNumber},
		{"integer below -(2^53-1)", int64(-MaxSafeInteger - 1), ErrNumber},
		{"largest int64", int64(math.MaxInt64), ErrNumber},
		{"smallest int64", int64(math.MinInt64), ErrNumber},
		{"largest uint64", uint64(math.MaxUint64), ErrNumber},
		{"large int in a struct", record{Size: MaxSafeInteger + 1, Tags: []string{}}, ErrNumber},
		{"large uint in a map", map[string]uint64{"n": 1 << 60}, ErrNumber},
		{"large int in a nested slice", [][]int64{{1}, {1 << 60}}, ErrNumber},
		{"large int as json.Number", json.Number("9007199254740993"), ErrNumber},
		{"duplicate names in a raw message", json.RawMessage(`{"a":1,"a":2}`), ErrDuplicateKey},
		{"invalid UTF-8 in a raw message", json.RawMessage("\"\xff\""), ErrInvalidUTF8},
		{"cyclic pointers", cyclic, ErrTooDeep},
		{"deep nesting", deepSlice, ErrTooDeep},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Marshal(tt.in)
			if !errors.Is(err, tt.want) {
				t.Fatalf("Marshal error = %v, want %v (output %q)", err, tt.want, got)
			}
		})
	}
}

type node struct {
	Next *node `json:"next"`
}

// Errors from encoding/json itself are passed on, wrapped.
func TestMarshalEncodingErrors(t *testing.T) {
	tests := []struct {
		name string
		in   any
	}{
		{"NaN", math.NaN()},
		{"infinity", math.Inf(1)},
		{"channel", make(chan int)},
		{"function", func() {}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Marshal(tt.in)
			if err == nil {
				t.Fatalf("Marshal succeeded with %q", got)
			}
			var ute *json.UnsupportedTypeError
			var uve *json.UnsupportedValueError
			if !errors.As(err, &ute) && !errors.As(err, &uve) {
				t.Errorf("error %v is not an encoding/json error", err)
			}
		})
	}
}

func TestMarshalDeepButAllowed(t *testing.T) {
	v := any("x")
	for range MaxDepth - 1 {
		v = []any{v}
	}
	got, err := Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Repeat("[", MaxDepth-1) + `"x"` + strings.Repeat("]", MaxDepth-1); string(got) != want {
		t.Errorf("got %s", got)
	}
}

// A record gives the same bytes and the same digest however its map was
// built.
func TestMarshalIsStable(t *testing.T) {
	first, err := Marshal(map[string]any{"a": 1, "b": []int{1, 2}, "c": map[string]int{"x": 1, "y": 2}})
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		m := map[string]any{}
		for _, k := range []string{"c", "b", "a"} {
			switch k {
			case "a":
				m[k] = 1
			case "b":
				m[k] = []int{1, 2}
			case "c":
				m[k] = map[string]int{"y": 2, "x": 1}
			}
		}
		got, err := Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(first) || Sum(got) != Sum(first) {
			t.Fatalf("got %s, want %s", got, first)
		}
	}
}

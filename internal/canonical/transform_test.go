// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package canonical

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestTransform(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		// Whitespace and structure.
		{"object with whitespace", " {\n\t\"a\" : 1 ,\r\n \"b\":[ 1 , 2 ] } ", `{"a":1,"b":[1,2]}`},
		{"empty object", `{}`, `{}`},
		{"empty array", `[ ]`, `[]`},
		{"nested empty", `{"a":{},"b":[],"c":[{}]}`, `{"a":{},"b":[],"c":[{}]}`},
		{"array order is kept", `[3,1,2]`, `[3,1,2]`},
		{"literals", `[true,false,null]`, `[true,false,null]`},
		{"top-level string", ` "x" `, `"x"`},
		{"top-level number", ` 4.50 `, `4.5`},
		{"top-level literal", "true\n", `true`},
		{"null", `null`, `null`},

		// Key order is by UTF-16 code unit, applied at every level.
		{"keys sorted", `{"b":1,"a":2,"c":3}`, `{"a":2,"b":1,"c":3}`},
		{"keys sorted at every level", `{"z":{"y":1,"x":2},"a":[{"d":1,"c":2}]}`, `{"a":[{"c":2,"d":1}],"z":{"x":2,"y":1}}`},
		{"upper case before lower", `{"a":1,"B":2,"A":3,"b":4}`, `{"A":3,"B":2,"a":1,"b":4}`},
		{"prefix before longer", `{"ab":1,"a":2,"":3}`, `{"":3,"a":2,"ab":1}`},
		{"digits before letters", `{"a":1,"10":2,"9":3}`, `{"10":2,"9":3,"a":1}`},
		{
			// U+FB33 is below U+1F600 as a code point and above it as UTF-16
			// (the emoji is the pair D83D DE00), so only UTF-16 order puts the
			// emoji first.
			"non-BMP key sorts by UTF-16",
			"{\"\uFB33\":1,\"\U0001F600\":2}",
			"{\"\U0001F600\":2,\"\uFB33\":1}",
		},
		{
			"non-BMP key before U+E000",
			"{\"\uE000\":1,\"\U00010000\":2}",
			"{\"\U00010000\":2,\"\uE000\":1}",
		},
		{
			"escaped and literal spellings sort alike",
			`{"\u00f6":1,"\ud83d\ude00":2,"\u20ac":3}`,
			"{\"\u00f6\":1,\"\u20ac\":3,\"\U0001F600\":2}",
		},

		// Strings: one spelling for each character.
		{"short escapes", `"\b\t\n\f\r\"\\"`, `"\b\t\n\f\r\"\\"`},
		{"solidus escape is dropped", `"a\/b"`, `"a/b"`},
		{"control characters use lowercase hex", `"\u0000\u001f\u000F\u0007"`, `"\u0000\u001f\u000f\u0007"`},
		{"escaped letter is written plain", `"\u0041\u00e9"`, "\"A\u00e9\""},
		{"escaped quote and backslash", `"\u0022\u005c"`, `"\"\\"`},
		{"delete is not escaped", `"\u007f"`, "\"\u007f\""},
		{"line separator is not escaped", `"\u2028\u2029"`, "\"\u2028\u2029\""},
		{"literal non-ASCII is kept", "\"€ö\U0001F600\"", "\"€ö\U0001F600\""},
		{"surrogate pair becomes one character", `"\ud83d\ude00"`, "\"\U0001F600\""},
		{"surrogate pair in upper case", `"\uD83D\uDE00"`, "\"\U0001F600\""},
		{"HTML characters are not escaped", `"<script>&"`, `"<script>&"`},
		{"escaped HTML characters are written plain", `"\u003c\u003e\u0026"`, `"<>&"`},
		{"NUL in a key", `{"\u0000":1}`, `{"\u0000":1}`},

		// Numbers, written as ECMAScript writes them.
		{"trailing zero", `4.50`, `4.5`},
		{"upper-case exponent", `1E30`, `1e+30`},
		{"small exponent", `2e-3`, `0.002`},
		{"long fraction", `333333333.33333329`, `333333333.3333333`},
		{"many zeros", `0.000000000000000000000000001`, `1e-27`},
		{"negative zero", `-0`, `0`},
		{"negative zero with fraction", `-0.0`, `0`},
		{"zero with exponent", `0e5`, `0`},
		{"zero underflow is zero", `0e-400`, `0`},
		{"exponent plus", `1e+2`, `100`},
		{"fraction and exponent", `1.5e3`, `1500`},
		{"below 1e21 stays plain", `1e20`, `100000000000000000000`},
		{"from 1e21 uses an exponent", `1e21`, `1e+21`},
		{"1e-6 stays plain", `0.000001`, `0.000001`},
		{"below 1e-6 uses an exponent", `0.0000001`, `1e-7`},
		{"smallest double", `5e-324`, `5e-324`},
		{"largest double", `1.7976931348623157e308`, `1.7976931348623157e+308`},
		{"negative number", `-4.50`, `-4.5`},
		{"integer is unchanged", `123456789`, `123456789`},
		{"15 digits", `123456789012345`, `123456789012345`},
		{"largest safe integer", `9007199254740991`, `9007199254740991`},
		{"negative safe integer", `-9007199254740991`, `-9007199254740991`},
		{"2^53 is exact", `9007199254740992`, `9007199254740992`},
		{"exact integer beyond 2^53", `9007199254740994`, `9007199254740994`},
		{"exact 21 digit integer", `100000000000000000000`, `100000000000000000000`},
		{"fraction makes it a double", `9007199254740993.0`, `9007199254740992`},
		{"exponent makes it a double", `9007199254740993e0`, `9007199254740992`},
		{"numbers inside structures", `{"n":[1E30,4.50,{"m":2e-3}]}`, `{"n":[1e+30,4.5,{"m":0.002}]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Transform([]byte(tt.in))
			if err != nil {
				t.Fatalf("Transform(%q): %v", tt.in, err)
			}
			if string(got) != tt.want {
				t.Errorf("Transform(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
			again, err := Transform(got)
			if err != nil {
				t.Fatalf("Transform of the output %q: %v", got, err)
			}
			if !bytes.Equal(again, got) {
				t.Errorf("not idempotent: %q became %q", got, again)
			}
		})
	}
}

// Examples published with RFC 8785 itself.
func TestTransformRFCExamples(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			// The sample that opens the description of the scheme: numbers,
			// strings with every kind of escape, and literals.
			"sample",
			`{
  "numbers": [333333333.33333329, 1E30, 4.50, 2e-3, 0.000000000000000000000000001],
  "string": "\u20ac$\u000F\u000aA'\u0042\u0022\u005c\\\"\/",
  "literals": [null, true, false]
}`,
			`{"literals":[null,true,false],"numbers":[333333333.3333333,1e+30,4.5,0.002,1e-27],"string":"€$\u000f\nA'B\"\\\\\"/"}`,
		},
		{
			// Section 3.2.3: the properties are sorted by UTF-16 code units.
			"sorting",
			`{
  "\u20ac": "Euro Sign",
  "\r": "Carriage Return",
  "\ufb33": "Hebrew Letter Dalet With Dagesh",
  "1": "One",
  "\ud83d\ude00": "Emoji: Grinning Face",
  "\u0080": "Control",
  "\u00f6": "Latin Small Letter O With Diaeresis"
}`,
			"{\"\\r\":\"Carriage Return\",\"1\":\"One\",\"\u0080\":\"Control\",\"\u00f6\":\"Latin Small Letter O With Diaeresis\"," +
				"\"\u20ac\":\"Euro Sign\",\"\U0001F600\":\"Emoji: Grinning Face\",\"\uFB33\":\"Hebrew Letter Dalet With Dagesh\"}",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Transform([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

// Appendix B of RFC 8785: IEEE 754 bit patterns and their ECMAScript
// spelling. NaN and infinity have no JSON text, so they are not here.
var rfcNumbers = []struct {
	bits uint64
	want string
}{
	{0x0000000000000000, "0"},
	{0x8000000000000000, "0"},
	{0x0000000000000001, "5e-324"},
	{0x8000000000000001, "-5e-324"},
	{0x7fefffffffffffff, "1.7976931348623157e+308"},
	{0xffefffffffffffff, "-1.7976931348623157e+308"},
	{0x4340000000000000, "9007199254740992"},
	{0xc340000000000000, "-9007199254740992"},
	{0x4430000000000000, "295147905179352830000"},
	{0x44b52d02c7e14af5, "9.999999999999997e+22"},
	{0x44b52d02c7e14af6, "1e+23"},
	{0x44b52d02c7e14af7, "1.0000000000000001e+23"},
	{0x444b1ae4d6e2ef4e, "999999999999999700000"},
	{0x444b1ae4d6e2ef4f, "999999999999999900000"},
	{0x444b1ae4d6e2ef50, "1e+21"},
	{0x3eb0c6f7a0b5ed8c, "9.999999999999997e-7"},
	{0x3eb0c6f7a0b5ed8d, "0.000001"},
	{0x41b3de4355555553, "333333333.3333332"},
	{0x41b3de4355555554, "333333333.33333325"},
	{0x41b3de4355555555, "333333333.3333333"},
	{0x41b3de4355555556, "333333333.3333334"},
	{0x41b3de4355555557, "333333333.33333343"},
	{0xbecbf647612f3696, "-0.0000033333333333333333"},
	{0x43143ff3c1cb0959, "1424953923781206.2"},
}

func TestTransformRFCNumbers(t *testing.T) {
	for _, tt := range rfcNumbers {
		t.Run(tt.want, func(t *testing.T) {
			f := math.Float64frombits(tt.bits)
			// Spell the input in a form unlike the expected output.
			in := "[" + strconv.FormatFloat(f, 'e', -1, 64) + "]"
			got, err := Transform([]byte(in))
			if err != nil {
				t.Fatalf("Transform(%s): %v", in, err)
			}
			if want := "[" + tt.want + "]"; string(got) != want {
				t.Errorf("Transform(%s) = %s, want %s", in, got, want)
			}
		})
	}
}

// The RFC author's test files: each input must give the matching output,
// byte for byte, and the output must equal the hex dump kept beside it.
func TestTransformAuthorFiles(t *testing.T) {
	fsys := os.DirFS("testdata/cyberphone")
	inputs, err := fs.Glob(fsys, "input/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 6 {
		t.Fatalf("found %d input files, want 6", len(inputs))
	}
	for _, p := range inputs {
		name := strings.TrimSuffix(path.Base(p), ".json")
		t.Run(name, func(t *testing.T) {
			in := readFile(t, fsys, p)
			want := readFile(t, fsys, "output/"+name+".json")
			hexDump := string(readFile(t, fsys, "outhex/"+name+".txt"))
			dumped, err := hex.DecodeString(strings.Join(strings.Fields(hexDump), ""))
			if err != nil {
				t.Fatalf("outhex/%s.txt: %v", name, err)
			}
			if !bytes.Equal(want, dumped) {
				t.Fatalf("fixture files disagree: output/%s.json and outhex/%s.txt", name, name)
			}
			got, err := Transform(in)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

// The first 1000 lines of the RFC author's ES6 number file. Each line is
// the bits of a double in hex and the text ECMAScript gives it.
func TestTransformAuthorNumbers(t *testing.T) {
	fsys := os.DirFS("testdata/cyberphone")
	data := readFile(t, fsys, "es6numbers-1000.txt")
	const wantDigest = "be18b62b6f69cdab33a7e0dae0d9cfa869fda80ddc712221570f9f40a5878687"
	if got := hex.EncodeToString(sha256Sum(data)); got != wantDigest {
		t.Fatalf("es6numbers-1000.txt has digest %s, want %s", got, wantDigest)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 1000 {
		t.Fatalf("%d lines, want 1000", len(lines))
	}
	failures := 0
	for n, line := range lines {
		hexBits, want, ok := strings.Cut(line, ",")
		if !ok {
			t.Fatalf("line %d: no comma", n+1)
		}
		bits, err := strconv.ParseUint(hexBits, 16, 64)
		if err != nil {
			t.Fatalf("line %d: %v", n+1, err)
		}
		f := math.Float64frombits(bits)
		inputs := []string{
			strconv.FormatFloat(f, 'e', -1, 64), // always an exponent
			strconv.FormatFloat(f, 'g', -1, 64),
			want, // canonical text is a fixed point
		}
		for _, in := range inputs {
			got, err := Transform([]byte(in))
			if err != nil || string(got) != want {
				failures++
				if failures <= 10 {
					t.Errorf("line %d (%s): Transform(%q) = %q, %v; want %q", n+1, hexBits, in, got, err, want)
				}
			}
		}
	}
	if failures > 10 {
		t.Errorf("%d failures in all", failures)
	}
}

func TestTransformRejects(t *testing.T) {
	deep := func(open, closing string, n int) string {
		return strings.Repeat(open, n) + strings.Repeat(closing, n)
	}
	tests := []struct {
		name string
		in   string
		want error
	}{
		// Duplicate names, however they are spelled.
		{"duplicate key", `{"a":1,"a":2}`, ErrDuplicateKey},
		{"duplicate key through an escape", `{"a":1,"\u0061":2}`, ErrDuplicateKey},
		{"duplicate non-ASCII key", `{"é":1,"\u00e9":2}`, ErrDuplicateKey},
		{"duplicate empty key", `{"":1,"":2}`, ErrDuplicateKey},
		{"duplicate key in a nested object", `{"x":{"b":1,"b":1}}`, ErrDuplicateKey},
		{"duplicate key in an array element", `[{"a":1},{"b":1,"c":1,"b":2}]`, ErrDuplicateKey},
		{"duplicate key not adjacent in the input", `{"a":1,"b":2,"a":3}`, ErrDuplicateKey},

		// Text that is not well-formed Unicode.
		{"invalid byte in a string", "\"\xff\"", ErrInvalidUTF8},
		{"truncated sequence", "\"\xc3\"", ErrInvalidUTF8},
		{"overlong encoding", "\"\xc0\xaf\"", ErrInvalidUTF8},
		{"encoded surrogate", "\"\xed\xa0\x80\"", ErrInvalidUTF8},
		{"beyond U+10FFFF", "\"\xf4\x90\x80\x80\"", ErrInvalidUTF8},
		{"invalid byte in a key", "{\"a\xff\":1}", ErrInvalidUTF8},
		{"invalid byte outside strings", "[1,\xff]", ErrInvalidUTF8},
		{"lone high surrogate", `"\ud800"`, ErrInvalidUTF8},
		{"lone low surrogate", `"\udc00"`, ErrInvalidUTF8},
		{"high surrogate then a letter", `"\ud800a"`, ErrInvalidUTF8},
		{"high surrogate then an escape", `"\ud800\u0041"`, ErrInvalidUTF8},
		{"high surrogate twice", `"\ud800\ud800"`, ErrInvalidUTF8},
		{"low surrogate first", `"\udc00\ud800"`, ErrInvalidUTF8},
		{"lone surrogate in a key", `{"\ud800":1}`, ErrInvalidUTF8},
		{"lone surrogate in upper case", `"\uDFFF"`, ErrInvalidUTF8},

		// Numbers that a double cannot carry.
		{"integer above 2^53", `9007199254740993`, ErrNumber},
		{"negative integer above 2^53", `-9007199254740993`, ErrNumber},
		{"17 digit integer", `12345678901234567`, ErrNumber},
		{"largest uint64", `18446744073709551615`, ErrNumber},
		{"smallest int64", `-9223372036854775808`, ErrNumber},
		{"integer of 22 digits", `1000000000000000000000`, ErrNumber},
		{"very long integer", strings.Repeat("9", 5000), ErrNumber},
		{"unsafe integer in an array", `[1,[9007199254740993]]`, ErrNumber},
		{"unsafe integer as a member value", `{"size":9007199254740993}`, ErrNumber},
		{"overflow", `1e400`, ErrNumber},
		{"negative overflow", `-1e400`, ErrNumber},
		{"underflow", `1e-400`, ErrNumber},
		{"underflow with fraction", `[0.5e-400]`, ErrNumber},

		// Malformed JSON.
		{"empty input", ``, ErrSyntax},
		{"only whitespace", " \n", ErrSyntax},
		{"NUL byte", "\x00", ErrSyntax},
		{"byte order mark", "\xef\xbb\xbf{}", ErrSyntax},
		{"unterminated object", `{`, ErrSyntax},
		{"unterminated array", `[1,2`, ErrSyntax},
		{"unterminated string", `"abc`, ErrSyntax},
		{"unmatched closer", `[]]`, ErrSyntax},
		{"trailing comma in an array", `[1,]`, ErrSyntax},
		{"trailing comma in an object", `{"a":1,}`, ErrSyntax},
		{"leading comma", `[,1]`, ErrSyntax},
		{"missing comma", `[1 2]`, ErrSyntax},
		{"missing colon", `{"a" 1}`, ErrSyntax},
		{"missing value", `{"a":}`, ErrSyntax},
		{"member without a value", `{"a"}`, ErrSyntax},
		{"unquoted key", `{a:1}`, ErrSyntax},
		{"single quotes", `'a'`, ErrSyntax},
		{"two values", `1 2`, ErrSyntax},
		{"two objects", `{} {}`, ErrSyntax},
		{"trailing garbage", `{"a":1}x`, ErrSyntax},
		{"comment", "// c\n1", ErrSyntax},
		{"raw newline in a string", "\"a\nb\"", ErrSyntax},
		{"raw tab in a string", "\"a\tb\"", ErrSyntax},
		{"unknown escape", `"\x41"`, ErrSyntax},
		{"short unicode escape", `"\u00"`, ErrSyntax},
		{"bad unicode escape", `"\u00zz"`, ErrSyntax},
		{"leading zero", `01`, ErrSyntax},
		{"leading zeros on a long integer", `0123456789012345678901`, ErrSyntax},
		{"plus sign", `+1`, ErrSyntax},
		{"bare fraction", `.5`, ErrSyntax},
		{"trailing dot", `1.`, ErrSyntax},
		{"hex number", `0x10`, ErrSyntax},
		{"lone minus", `-`, ErrSyntax},
		{"empty exponent", `1e`, ErrSyntax},
		{"NaN", `NaN`, ErrSyntax},
		{"Infinity", `Infinity`, ErrSyntax},
		{"truncated literal", `tru`, ErrSyntax},
		{"literal with a tail", `nulll`, ErrSyntax},
		{"upper-case literal", `TRUE`, ErrSyntax},
		{"number with underscore", `1_000`, ErrSyntax},

		// Depth.
		{"65 arrays", deep("[", "]", MaxDepth+1), ErrTooDeep},
		{"65 objects", strings.Repeat(`{"a":`, MaxDepth+1) + `1` + strings.Repeat("}", MaxDepth+1), ErrTooDeep},
		{"unclosed and too deep", strings.Repeat("[", MaxDepth+1), ErrTooDeep},
		{"too deep behind a string with a bracket", `["[",` + strings.Repeat("[", MaxDepth) + `]`, ErrTooDeep},
		{"a million arrays", deep("[", "]", 1_000_000), ErrTooDeep},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Transform([]byte(tt.in))
			if !errors.Is(err, tt.want) {
				t.Fatalf("Transform error = %v, want %v (output %q)", err, tt.want, got)
			}
			if got != nil {
				t.Errorf("Transform returned %q with an error", got)
			}
		})
	}
}

func TestTransformNil(t *testing.T) {
	if _, err := Transform(nil); !errors.Is(err, ErrSyntax) {
		t.Errorf("Transform(nil) error = %v, want %v", err, ErrSyntax)
	}
}

// Look-alikes of the rejected inputs that are valid.
func TestTransformAccepts(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"keys differing in case", `{"a":1,"A":2}`, `{"A":2,"a":1}`},
		{"same name at two levels", `{"a":{"a":1},"b":{"a":2}}`, `{"a":{"a":1},"b":{"a":2}}`},
		{"same name in two array elements", `[{"a":1},{"a":2}]`, `[{"a":1},{"a":2}]`},
		{"escaped backslash before u", `"\\ud800"`, `"\\ud800"`},
		{"surrogate pair at the end of a key", `{"x\ud83d\ude00":1}`, "{\"x\U0001F600\":1}"},
		{"brackets inside strings", `["[[[[", "]]]]", "{", "}"]`, `["[[[[","]]]]","{","}"]`},
		{"escaped quote before a bracket", `["\"[[[["]`, `["\"[[[["]`},
		{"digits inside strings", `"9007199254740993"`, `"9007199254740993"`},
		{"unsafe integer as a string value", `{"size":"18446744073709551615"}`, `{"size":"18446744073709551615"}`},
		{"digits inside a key", `{"9007199254740993":1}`, `{"9007199254740993":1}`},
		{"non-character U+FFFF", "\"\uFFFF\"", "\"\uFFFF\""},
		{"escaped NUL", `"\u0000"`, `"\u0000"`},
		{"maximum depth", strings.Repeat("[", MaxDepth) + strings.Repeat("]", MaxDepth), strings.Repeat("[", MaxDepth) + strings.Repeat("]", MaxDepth)},
		{"maximum depth of objects", strings.Repeat(`{"a":`, MaxDepth) + `1` + strings.Repeat("}", MaxDepth), strings.Repeat(`{"a":`, MaxDepth) + `1` + strings.Repeat("}", MaxDepth)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Transform([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestTransformLimits(t *testing.T) {
	t.Run("input of exactly the maximum size", func(t *testing.T) {
		in := append([]byte("1"), bytes.Repeat([]byte(" "), MaxInputBytes-1)...)
		got, err := Transform(in)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "1" {
			t.Errorf("got %q, want 1", got)
		}
	})
	t.Run("input one byte over", func(t *testing.T) {
		in := append([]byte("1"), bytes.Repeat([]byte(" "), MaxInputBytes)...)
		if _, err := Transform(in); !errors.Is(err, ErrTooLarge) {
			t.Errorf("error = %v, want %v", err, ErrTooLarge)
		}
	})
	t.Run("a document the size of a large generation", func(t *testing.T) {
		const entries = 5000
		obj := make(map[string]string, entries)
		for i := range entries {
			obj["Package/pkg"+strconv.Itoa(i)] = Sum([]byte{byte(i), byte(i >> 8)}).String()
		}
		in, err := json.Marshal(map[string]any{"objects": obj})
		if err != nil {
			t.Fatal(err)
		}
		got, err := Transform(in)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(in) {
			t.Errorf("output is %d bytes, input %d", len(got), len(in))
		}
	})
}

func TestTransformLeavesInputAlone(t *testing.T) {
	in := []byte(` { "b" : 1E2 , "a" : "\u0041" } `)
	orig := bytes.Clone(in)
	out, err := Transform(in)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(in, orig) {
		t.Errorf("input changed to %q", in)
	}
	out[0] = 'X'
	if !bytes.Equal(in, orig) {
		t.Errorf("output shares memory with the input")
	}
}

// Errors name the kind of problem and nothing from the input.
func TestTransformErrorsDoNotQuoteInput(t *testing.T) {
	const secret = "hunter2-secret-value"
	inputs := []string{
		`{"` + secret + `":1,"` + secret + `":2}`,
		`[` + secret + `]`,
		`"` + secret + "\xff\"",
		`{"` + secret + `":1e400}`,
		`"` + secret + `\x"`,
		`{"k":"` + secret + `\ud800"}`,
		`{"` + secret + `"}`,
		`[1,` + secret + `]`,
	}
	for _, in := range inputs {
		_, err := Transform([]byte(in))
		if err == nil {
			t.Errorf("Transform(%q) succeeded", in)
			continue
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "hunter") {
			t.Errorf("error %q quotes the input", err)
		}
	}
}

func TestTransformOutputIsDeterministicAcrossSpellings(t *testing.T) {
	spellings := []string{
		`{"a":1,"b":[true,null],"c":{"d":"x"}}`,
		`{"c":{"d":"x"},"b":[true,null],"a":1}`,
		"{ \"a\" : 1.0 ,\n\"b\":[ true , null ],\"c\":{\"d\":\"\\u0078\"} }",
	}
	var first []byte
	for i, s := range spellings {
		got, err := Transform([]byte(s))
		if err != nil {
			t.Fatalf("spelling %d: %v", i, err)
		}
		if first == nil {
			first = got
			continue
		}
		if diff := cmp.Diff(string(first), string(got)); diff != "" {
			t.Errorf("spelling %d differs (-first +got):\n%s", i, diff)
		}
	}
}

func readFile(t *testing.T, fsys fs.FS, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sha256Sum(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}

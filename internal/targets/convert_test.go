// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/santhosh-tekuri/jsonschema/v6"
	yaml "go.yaml.in/yaml/v3"
)

// typesSchema has one field of each JSON type, to show that the converter
// types a value from the schema whichever type that is.
const typesSchema = `{
  "type": "object",
  "properties": {
    "s": {"type": "string"},
    "i": {"type": "integer"},
    "n": {"type": "number"},
    "b": {"type": "boolean"},
    "z": {"type": ["null", "integer"]},
    "l": {"type": "array", "items": {"type": "integer"}},
    "m": {"type": "object", "additionalProperties": {"type": "boolean"}},
    "r": {"$ref": "#/$defs/ref"}
  },
  "$defs": {"ref": {"type": "boolean"}}
}`

func compileInline(t *testing.T, src string) *jsonschema.Schema {
	t.Helper()
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(src))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("inline.json", doc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("inline.json")
	if err != nil {
		t.Fatal(err)
	}
	return sch
}

func convertYAML(t *testing.T, sch *jsonschema.Schema, src string) (any, *converter) {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	c := newConverter()
	return c.convert(doc.Content[0], sch, "", "", 0), c
}

func TestConvertTypesFromTheSchema(t *testing.T) {
	sch := compileInline(t, typesSchema)
	tests := []struct {
		name string
		src  string
		want any
	}{
		{"a string keeps what it looks like", "s: yes", map[string]any{"s": "yes"}},
		{"a string that looks like a number", "s: 1.10", map[string]any{"s": "1.10"}},
		{"a string that looks like null", "s: null", map[string]any{"s": "null"}},
		{"an empty string", "s:", map[string]any{"s": ""}},
		{"a quoted string", `s: "12"`, map[string]any{"s": "12"}},
		{"an integer", "i: 42", map[string]any{"i": int64(42)}},
		{"a negative integer", "i: -7", map[string]any{"i": int64(-7)}},
		{"a number as a float", "n: 1.5", map[string]any{"n": 1.5}},
		{"a number with an exponent", "n: 1e3", map[string]any{"n": 1000.0}},
		{"a number without a whole part", "n: .5", map[string]any{"n": 0.5}},
		{"a number with a trailing dot", "n: 1.", map[string]any{"n": 1.0}},
		{"an integer as a number", "n: 3", map[string]any{"n": 3.0}},
		{"true", "b: true", map[string]any{"b": true}},
		{"False", "b: False", map[string]any{"b": false}},
		{"a boolean through a reference", "r: TRUE", map[string]any{"r": true}},
		{"null where null is allowed", "z: null", map[string]any{"z": nil}},
		{"tilde where null is allowed", "z: ~", map[string]any{"z": nil}},
		{"empty where null is allowed", "z:", map[string]any{"z": nil}},
		{"an integer where null is allowed", "z: 3", map[string]any{"z": int64(3)}},
		{"a list of integers", "l: [1, 2, 3]", map[string]any{"l": []any{int64(1), int64(2), int64(3)}}},
		{"a block list", "l:\n  - 1\n  - 2", map[string]any{"l": []any{int64(1), int64(2)}}},
		{"a mapping of booleans", "m: {a: true, b: false}", map[string]any{"m": map[string]any{"a": true, "b": false}}},
		{"keys are always strings", "m: {NO: true, 1.10: false, on: true}", map[string]any{"m": map[string]any{"NO": true, "1.10": false, "on": true}}},
		{"an unknown field is read as strings", "other: {x: yes, y: [1, 2]}", map[string]any{"other": map[string]any{"x": "yes", "y": []any{"1", "2"}}}},
		{"an alias", "m: {a: &t true, b: *t}", map[string]any{"m": map[string]any{"a": true, "b": true}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, c := convertYAML(t, sch, tc.src)
			if len(c.issues) != 0 {
				t.Fatalf("unexpected issues: %+v", c.issues)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("convert (-want +got):\n%s", diff)
			}
		})
	}
}

func TestConvertRefusesGuesses(t *testing.T) {
	sch := compileInline(t, typesSchema)
	tests := []struct {
		name string
		src  string
		path string
		msg  string
	}{
		{"yes is not a boolean", "b: yes", "b", "must be true or false"},
		{"on is not a boolean", "b: on", "b", "must be true or false"},
		{"a quoted true is a string", `b: "true"`, "b", "must be true or false"},
		{"1 is not a boolean", "b: 1", "b", "must be true or false"},
		{"a quoted integer", `i: "1"`, "i", "must be an integer"},
		{"a float for an integer", "i: 1.0", "i", "must be an integer"},
		{"hex", "i: 0x10", "i", "must be an integer"},
		{"octal", "i: 0o10", "i", "must be an integer"},
		{"underscores", "i: 1_000", "i", "must be an integer"},
		{"sexagesimal", "i: 1:30", "i", "must be an integer"},
		{"infinity", "n: .inf", "n", "must be a number"},
		{"not a number", "n: .nan", "n", "must be a number"},
		{"two dots", "n: 1.5.2", "n", "must be a number"},
		{"a lone dot", "n: .", "n", "must be a number"},
		{"a lone sign", "n: +", "n", "must be a number"},
		{"a bad exponent", "n: 1e", "n", "must be a number"},
		{"a quoted null", `z: "null"`, "z", "must be null or an integer"},
		{"a list item", "l: [1, a]", "l[1]", "must be an integer"},
		{"a mapping value", "m: {a: true, b: no}", "m.b", "must be true or false"},
		{"a mapping for a scalar", "i: {a: 1}", "i", "must be an integer, got a mapping"},
		{"a list for a scalar", "s: [a]", "s", "must be a string, got a list"},
		{"a scalar for a list", "l: 3", "l", "must be a list, got"},
		{"a tag", "i: !!int 3", "i", "explicit YAML tags"},
		{"an empty value for a number", "i:", "i", "got an empty value"},
		{"duplicate key", "i: 1\ni: 2", "i", "duplicate key; first defined on line 1"},
		{"a mapping key that is a list", "? [a]\n: b", "", "mapping keys must be strings"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, c := convertYAML(t, sch, tc.src)
			if len(c.issues) != 1 {
				t.Fatalf("got %d issues, want 1: %+v", len(c.issues), c.issues)
			}
			is := c.issues[0]
			if is.pos.Path != tc.path || !strings.Contains(is.msg, tc.msg) {
				t.Errorf("issue at %q: %q, want one at %q containing %q", is.pos.Path, is.msg, tc.path, tc.msg)
			}
			if is.pos.Line == 0 {
				t.Errorf("issue has no line: %+v", is)
			}
		})
	}
}

func TestConvertAliasLimits(t *testing.T) {
	sch := compileInline(t, `{"type": "object"}`)
	_, c := convertYAML(t, sch, strings.Join(aliasBomb("", 12, 9), "\n"))
	if len(c.issues) != 1 || !strings.Contains(c.issues[0].msg, "expands") {
		t.Fatalf("issues = %+v, want one about expansion", c.issues)
	}
	if c.nodes > MaxNodes+MaxNodes/10 {
		t.Errorf("visited %d nodes, far past the budget of %d", c.nodes, MaxNodes)
	}
}

func TestFieldPaths(t *testing.T) {
	tests := []struct{ path, key, want string }{
		{"", "spec", "spec"},
		{"spec", "connector", "spec.connector"},
		{"metadata.labels", "os.version", `metadata.labels["os.version"]`},
		{"metadata.labels", "a b", `metadata.labels["a b"]`},
		{"metadata.labels", "1x", `metadata.labels["1x"]`},
		{"metadata.labels", "x-1", "metadata.labels.x-1"},
		{"", "a.b", `["a.b"]`},
	}
	for _, tc := range tests {
		if got := joinField(tc.path, tc.key); got != tc.want {
			t.Errorf("joinField(%q, %q) = %q, want %q", tc.path, tc.key, got, tc.want)
		}
	}
	if got := escapePointer("a/b~c"); got != "a~1b~0c" {
		t.Errorf("escapePointer = %q", got)
	}
}

func TestSnippet(t *testing.T) {
	tests := []struct{ in, want string }{
		{"short", `"short"`},
		{"two\nlines", `"two..."`},
		{strings.Repeat("a", 50), `"` + strings.Repeat("a", 40) + `..."`},
		{strings.Repeat("é", 50), `"` + strings.Repeat("é", 40) + `..."`},
		{"", `""`},
	}
	for _, tc := range tests {
		if got := snippet(tc.in); got != tc.want {
			t.Errorf("snippet(%q) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

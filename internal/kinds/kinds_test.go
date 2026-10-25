// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	builtin "github.com/opafra/lemano/kinds"
)

func TestBuiltin(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatalf("the built-in kinds do not load: %v", err)
	}
	k, ok := set.Get("Sysctl")
	if !ok {
		t.Fatal("no Sysctl kind")
	}
	if k.Version == "" || !k.Safety.NeedsVM || !slicesEqual(k.Identity, []string{"key"}) || k.ReadScript == "" {
		t.Errorf("Sysctl = %+v", k)
	}
	if got := k.Adapters["any"].Needs; !slicesEqual(got, []string{"sysctl"}) {
		t.Errorf("Sysctl needs %v", got)
	}
	if !strings.Contains(set.Helpers(), "lemano_emit_object()") {
		t.Error("the helper library is not loaded")
	}
	// The kinds come in the reading order.
	last := -1
	for _, name := range set.Names() {
		i := indexOf(Order, name)
		if i <= last {
			t.Errorf("%s is out of order in %v", name, set.Names())
		}
		last = i
	}
}

func slicesEqual(a, b []string) bool { return cmp.Equal(a, b) }

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}
	return -1
}

// kindFS returns the built-in files with the Sysctl kind's files changed
// by edit.
func kindFS(t *testing.T, edit func(m fstest.MapFS)) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	for _, name := range []string{"helpers.sh", "sysctl/kind.yaml", "sysctl/schema.json", "sysctl/read.sh"} {
		b, err := fs.ReadFile(builtin.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		m[name] = &fstest.MapFile{Data: b}
	}
	if edit != nil {
		edit(m)
	}
	return m
}

func replaceIn(m fstest.MapFS, name, old, repl string) {
	m[name] = &fstest.MapFile{Data: []byte(strings.Replace(string(m[name].Data), old, repl, 1))}
}

func TestLoadRefuses(t *testing.T) {
	tests := []struct {
		name string
		edit func(m fstest.MapFS)
		want string
	}{
		{"another contract format", func(m fstest.MapFS) { replaceIn(m, "sysctl/kind.yaml", "format: 1", "format: 2") }, "contract format 2"},
		{"missing identity", func(m fstest.MapFS) { replaceIn(m, "sysctl/kind.yaml", "identity: [key]", "") }, "does not match the contract"},
		{"unknown key", func(m fstest.MapFS) { replaceIn(m, "sysctl/kind.yaml", "family: linux", "family: linux\ncolour: blue") }, "does not match the contract"},
		{"bad version", func(m fstest.MapFS) { replaceIn(m, "sysctl/kind.yaml", "version: 1.0.0", "version: v1") }, "does not match the contract"},
		{"folder name", func(m fstest.MapFS) {
			for _, f := range []string{"kind.yaml", "schema.json", "read.sh"} {
				m["sysctls/"+f] = m["sysctl/"+f]
				delete(m, "sysctl/"+f)
			}
		}, "folder sysctls holds kind Sysctl"},
		{"not in the order", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/kind.yaml", "kind: Sysctl", "kind: Sysctls")
			replaceIn(m, "sysctl/schema.json", "kinds/sysctl/", "kinds/sysctls/")
			for _, f := range []string{"kind.yaml", "schema.json", "read.sh"} {
				m["sysctls/"+f] = m["sysctl/"+f]
				delete(m, "sysctl/"+f)
			}
		}, "not in the reading order"},
		{"no read step", func(m fstest.MapFS) { delete(m, "sysctl/read.sh") }, "read sysctl/read.sh"},
		{"no helpers", func(m fstest.MapFS) { delete(m, "helpers.sh") }, "read helpers.sh"},
		{"invalid schema", func(m fstest.MapFS) { replaceIn(m, "sysctl/schema.json", `"type": "object"`, `"type": "thing"`) }, "schema.json"},
		{"schema of another draft", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/schema.json", "draft/2020-12/schema", "draft-07/schema#")
		}, "must declare $schema"},
		{"external reference", func(m fstest.MapFS) {
			replaceIn(m, "sysctl/schema.json", `"live": {`, `"live": { "$ref": "https://example.com/x.json",`)
		}, "schema.json"},
		{"volatile field not declared", func(m fstest.MapFS) { replaceIn(m, "sysctl/kind.yaml", "volatile: []", "volatile: [counter]") }, "volatile field counter"},
		{"carriage return", func(m fstest.MapFS) { m["sysctl/read.sh"] = &fstest.MapFile{Data: []byte(":\r\n")} }, "carriage returns"},
		{"not YAML", func(m fstest.MapFS) { m["sysctl/kind.yaml"] = &fstest.MapFile{Data: []byte("a: [")} }, "kind.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(kindFS(t, tt.edit))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func sysctlKind(t *testing.T) *Kind {
	t.Helper()
	set, err := Load(kindFS(t, nil))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("Sysctl")
	return k
}

func fields(pairs ...string) []Field {
	var out []Field
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, Field{Name: pairs[i], Value: []byte(pairs[i+1])})
	}
	return out
}

func TestDecodeAndValidateSysctl(t *testing.T) {
	k := sysctlKind(t)
	tests := []struct {
		name    string
		fields  []Field
		want    map[string]any
		invalid bool
	}{
		{
			name:   "live only",
			fields: fields("live", "32768\t60999"),
			want:   map[string]any{"live": "32768\t60999"},
		},
		{
			name: "live and persisted",
			fields: fields("live", "1", "persisted", "1", "source", "/etc/sysctl.d/99-x.conf",
				"sources.1.file", "/etc/sysctl.d/99-x.conf", "sources.1.value", "1",
				"sources.0.file", "/usr/lib/sysctl.d/50-default.conf", "sources.0.value", "0"),
			want: map[string]any{
				"live": "1", "persisted": "1", "source": "/etc/sysctl.d/99-x.conf",
				"sources": []any{
					map[string]any{"file": "/usr/lib/sysctl.d/50-default.conf", "value": "0"},
					map[string]any{"file": "/etc/sysctl.d/99-x.conf", "value": "1"},
				},
			},
		},
		{name: "persisted without its source", fields: fields("persisted", "1"), invalid: true},
		{name: "nothing", fields: nil, invalid: true},
		{name: "unknown field", fields: fields("live", "1", "colour", "blue"), invalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := k.DecodeStatus(tt.fields)
			if err != nil {
				t.Fatalf("DecodeStatus: %v", err)
			}
			verr := k.ValidateStatus(got)
			if tt.invalid {
				if verr == nil {
					t.Errorf("status %v passed validation", got)
				} else if strings.Contains(verr.Error(), "blue") {
					t.Errorf("the error repeats a value: %v", verr)
				}
				return
			}
			if verr != nil {
				t.Errorf("ValidateStatus: %v", verr)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("status (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDecodeTypes(t *testing.T) {
	sch := []byte(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": { "status": { "type": "object", "properties": {
    "n": { "type": "integer" }, "f": { "type": "number" }, "b": { "type": "boolean" },
    "s": { "type": ["string", "null"] }, "list": { "type": "array", "items": { "type": "integer" } },
    "obj": { "type": "object", "properties": { "x": { "type": "boolean" } } }
  } } }
}`)
	_, st, err := compileKindSchema("T", sch)
	if err != nil {
		t.Fatal(err)
	}
	k := &Kind{status: st}
	got, err := k.DecodeStatus(fields("n", "-12", "f", "1.5", "b", "true", "s", "x", "list.0", "3", "list.1", "4", "obj.x", "false", "extra", "e"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"n": int64(-12), "f": 1.5, "b": true, "s": "x", "list": []any{int64(3), int64(4)}, "obj": map[string]any{"x": false}, "extra": "e"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("status (-want +got):\n%s", diff)
	}
	for _, tt := range []struct {
		name   string
		fields []Field
	}{
		{"not an integer", fields("n", "1.0")},
		{"not a boolean", fields("b", "yes")},
		{"gap in an array", fields("list.0", "1", "list.2", "2")},
		{"leading zero index", fields("list.00", "1")},
		{"array without indexes", fields("list.a", "1")},
		{"value and fields", fields("obj", "1", "obj.x", "true")},
		{"field twice", fields("n", "1", "n", "2")},
		{"empty part", fields("obj..x", "true")},
		{"too deep", fields("a.b.c.d.e.f.g.h.i", "1")},
		{"invalid UTF-8", fields("s", "\xff")},
		{"object as a value", fields("obj", "1")},
	} {
		if _, err := k.DecodeStatus(tt.fields); err == nil {
			t.Errorf("%s: accepted", tt.name)
		} else if strings.Contains(err.Error(), "\xff") {
			t.Errorf("%s: error repeats the value", tt.name)
		}
	}
}

func TestSplitVolatile(t *testing.T) {
	k := &Kind{Volatile: []string{"mtime"}}
	stored, vol := k.SplitVolatile(map[string]any{"mtime": "t", "size": int64(3)})
	if diff := cmp.Diff(map[string]any{"size": int64(3)}, stored); diff != "" {
		t.Errorf("stored (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]any{"mtime": "t"}, vol); diff != "" {
		t.Errorf("volatile (-want +got):\n%s", diff)
	}
	if _, vol := k.SplitVolatile(map[string]any{"size": int64(3)}); vol != nil {
		t.Errorf("volatile = %v, want nil", vol)
	}
}

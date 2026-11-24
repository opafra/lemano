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

// fileKindFS returns the File kind's files, changed by edit.
func fileKindFS(t *testing.T, edit func(m fstest.MapFS)) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	for _, name := range []string{"helpers.sh", "file/kind.yaml", "file/schema.json", "file/read.sh"} {
		b, err := fs.ReadFile(builtin.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		m[name] = &fstest.MapFile{Data: b}
	}
	edit(m)
	return m
}

// The built-in kinds that have conventions list them, in the order of
// their schema; the others list none.
func TestBuiltinGroupDefaults(t *testing.T) {
	set, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]GroupDefault{
		"File":    {{"owner", "root"}, {"group", "root"}, {"mode", "0644"}},
		"Service": {{"state", "running"}},
		"Cron":    {{"user", "root"}, {"minute", "*"}, {"hour", "*"}, {"day", "*"}, {"month", "*"}, {"weekday", "*"}},
	}
	for _, k := range set.All() {
		if diff := cmp.Diff(want[k.Name], k.GroupDefaults()); diff != "" {
			t.Errorf("%s group defaults (-want +got):\n%s", k.Name, diff)
		}
	}
}

func TestLoadRefusesBadGroupDefaults(t *testing.T) {
	tests := []struct {
		name string
		edit func(m fstest.MapFS)
		want string
	}{
		{"the field's own default", func(m fstest.MapFS) {
			replaceIn(m, "file/kind.yaml", "groupDefaults:", "groupDefaults:\n  ensure: present")
		}, "ensure is the field's own default"},
		{"not a field", func(m fstest.MapFS) {
			replaceIn(m, "file/kind.yaml", "groupDefaults:", "groupDefaults:\n  colour: blue")
		}, "colour is not a field"},
		{"a value the schema refuses", func(m fstest.MapFS) {
			replaceIn(m, "file/kind.yaml", `mode: "0644"`, `mode: "rw"`)
		}, "mode"},
		{"a resource's content", func(m fstest.MapFS) {
			replaceIn(m, "file/kind.yaml", "groupDefaults:", "groupDefaults:\n  content: x")
		}, "content holds a resource's own content"},
		{"an empty list", func(m fstest.MapFS) {
			replaceIn(m, "file/kind.yaml", "groupDefaults:\n  owner: root\n  group: root\n  mode: \"0644\"\n", "groupDefaults: {}\n")
		}, "does not match the contract"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(fileKindFS(t, tt.edit))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load error = %v, want one containing %q", err, tt.want)
			}
		})
	}
	if _, err := Load(fileKindFS(t, func(fstest.MapFS) {})); err != nil {
		t.Errorf("the built-in File kind does not load: %v", err)
	}
}

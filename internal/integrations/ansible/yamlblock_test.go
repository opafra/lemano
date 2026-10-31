// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"errors"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// A block scalar's text is replaced in place: the header with its
// chomping indicator and comment, the indentation and the lines around it
// stay as the user wrote them.
func TestYAMLEditBlockScalar(t *testing.T) {
	task := func(header, body string) string {
		return "- name: Block\n  ansible.builtin.blockinfile:\n    path: /etc/app.conf\n    block: " + header + "\n" + body +
			"    marker: \"# {mark} app\"   # kept\n# a comment at the end\n"
	}
	cases := []struct {
		name, header, body, value, wantHeader, wantBody string
	}{
		{"literal", "|", "      a = 1\n      b = 2\n", "a = 1\nb = 3\n", "|", "      a = 1\n      b = 3\n"},
		{"literal, a comment next to the header", "|  # the block", "      a = 1\n", "x = 1\ny = 2\n", "|  # the block", "      x = 1\n      y = 2\n"},
		{"strip: no final line break", "|-", "      a = 1\n", "x = 1\n", "|-", "      x = 1\n"},
		{"strip: a final line break is dropped from the value", "|-", "      a\n      b\n", "a\nc\n\n", "|-", "      a\n      c\n"},
		{"clip: one final line break", "|", "      a\n", "z", "|", "      z\n"},
		{"keep: blank lines after the body belong to it", "|+", "      a\n\n", "b\n\n", "|+", "      b\n\n"},
		{"a blank line inside the body", "|", "      a\n\n      b\n", "a\n\nc\n", "|", "      a\n\n      c\n"},
		{"folded: a line break is a blank line", ">", "      a b\n", "one\ntwo\n", ">", "      one\n\n      two\n"},
		{"folded, strip", ">-", "      a b\n", "one\n", ">-", "      one\n"},
		{"deeper indentation kept", "|", "          a\n", "b\nc\n", "|", "          b\n          c\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := task(c.header, c.body)
			got, err := applyYAMLEdits([]byte(src), []yamlEdit{{Kind: editReplace, Path: []any{0, "ansible.builtin.blockinfile", "block"}, Value: c.value}})
			if err != nil {
				t.Fatal(err)
			}
			if want := task(c.wantHeader, c.wantBody); string(got) != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
			// The value reads back as the new text, with the line breaks
			// the indicator allows.
			var doc []map[string]any
			if err := yaml.Unmarshal(got, &doc); err != nil {
				t.Fatal(err)
			}
			read := doc[0]["ansible.builtin.blockinfile"].(map[string]any)["block"].(string)
			if strings.TrimRight(read, "\n") != strings.TrimRight(c.value, "\n") {
				t.Errorf("reads back %q, want %q", read, c.value)
			}
		})
	}
}

// The edit of a block scalar touches that value alone, in a vars file too
// and when the file has no final line break.
func TestYAMLEditBlockScalarInAVarsFile(t *testing.T) {
	src := "---\nbanner: |\n  Welcome\n  Staff only\nport: 22\n"
	got, err := applyYAMLEdits([]byte(src), []yamlEdit{{Kind: editReplace, Path: []any{"banner"}, Value: "Hello\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "---\nbanner: |\n  Hello\nport: 22\n"; string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	got, err = applyYAMLEdits([]byte("a: |\n  x\n  y"), []yamlEdit{{Kind: editReplace, Path: []any{"a"}, Value: "z\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "a: |\n  z" {
		t.Errorf("got %q", got)
	}
}

func TestYAMLEditBlockScalarRefuses(t *testing.T) {
	for name, c := range map[string]struct{ src, value string }{
		"an indentation indicator":              {"a: |2\n   x\n", "y\n"},
		"an empty new text":                     {"a: |\n  x\n", "\n"},
		"control characters":                    {"a: |\n  x\n", "y\x01\n"},
		"a first line that starts with a space": {"a: |\n  x\n", " y\n"},
		"an indented line in a folded scalar":   {"a: >\n  x\n", "y\n  z\n"},
		"text after the header":                 {"a: | x\n  x\n", "y\n"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := applyYAMLEdits([]byte(c.src), []yamlEdit{{Kind: editReplace, Path: []any{"a"}, Value: c.value}})
			if err == nil {
				t.Error("the edit was made")
			}
		})
	}
	if _, err := applyYAMLEdits([]byte("a: |2\n   x\n"), []yamlEdit{{Kind: editReplace, Path: []any{"a"}, Value: "y\n"}}); !errors.Is(err, errNotEditable) {
		t.Errorf("got %v, want errNotEditable", err)
	}
}

// A one-line value becomes a Vault value; a comment after it moves to the
// header, and the neighbours stay.
func TestYAMLEditVault(t *testing.T) {
	enc := "$ANSIBLE_VAULT;1.1;AES256\n6162\n6364\n"
	src := "- name: Line\n  ansible.builtin.lineinfile:\n    path: /etc/app.conf\n    line: \"token = x\"   # the token\n    state: present\n"
	got, err := applyYAMLEdits([]byte(src), []yamlEdit{{Kind: editVault, Path: []any{0, "ansible.builtin.lineinfile", "line"}, Value: enc}})
	if err != nil {
		t.Fatal(err)
	}
	want := "- name: Line\n  ansible.builtin.lineinfile:\n    path: /etc/app.conf\n    line: !vault |  # the token\n      $ANSIBLE_VAULT;1.1;AES256\n      6162\n      6364\n    state: present\n"
	if string(got) != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	for _, bad := range []string{
		"a: {b: c}\n",        // a flow mapping
		"a: |\n  x\n",        // a block scalar
		"a: !vault |\n  x\n", // already a Vault value
		"a: [x]\n",           // a list
	} {
		path := []any{"a"}
		if strings.HasPrefix(bad, "a: {") {
			path = []any{"a", "b"}
		}
		if _, err := applyYAMLEdits([]byte(bad), []yamlEdit{{Kind: editVault, Path: path, Value: enc}}); err == nil {
			t.Errorf("a Vault value was written over %q", bad)
		}
	}
}

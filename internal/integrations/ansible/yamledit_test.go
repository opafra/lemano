// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"errors"
	"testing"

	"go.yaml.in/yaml/v3"
)

func mustParse(t *testing.T, src []byte) *yaml.Node {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Content[0]
}

func TestYAMLEditInPlace(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		edits []yamlEdit
		want  string
	}{{
		name: "block mapping, plain value with a comment",
		src: `---
# The app.
- name: Write the config
  ansible.builtin.copy:
    src: app.conf
    dest: /etc/app.conf
    mode: 0644   # read by all
`,
		edits: []yamlEdit{{Kind: editReplace, Path: []any{0, "ansible.builtin.copy", "mode"}, Value: "0600"}},
		want: `---
# The app.
- name: Write the config
  ansible.builtin.copy:
    src: app.conf
    dest: /etc/app.conf
    mode: 0600   # read by all
`,
	}, {
		name:  "single-quoted value",
		src:   "- file: {path: /etc/x, mode: '0644'}\n",
		edits: []yamlEdit{{Kind: editReplace, Path: []any{0, "file", "mode"}, Value: "0640"}},
		want:  "- file: {path: /etc/x, mode: '0640'}\n",
	}, {
		name:  "double-quoted value in a vars file",
		src:   "app_port: \"8080\"\napp_user: app # who runs it\n",
		edits: []yamlEdit{{Kind: editReplace, Path: []any{"app_port"}, Value: "9090"}},
		want:  "app_port: \"9090\"\napp_user: app # who runs it\n",
	}, {
		name:  "plain value that needs quotes",
		src:   "greeting: hello\n",
		edits: []yamlEdit{{Kind: editReplace, Path: []any{"greeting"}, Value: "a: b"}},
		want:  "greeting: \"a: b\"\n",
	}, {
		name: "remove an item of a list of names",
		src: `- name: Install the tools
  ansible.builtin.package:
    name:
      - curl
      - telnet   # old
      - vim
`,
		edits: []yamlEdit{{Kind: editDelete, Path: []any{0, "ansible.builtin.package", "name", 1}}},
		want: `- name: Install the tools
  ansible.builtin.package:
    name:
      - curl
      - vim
`,
	}, {
		name: "remove a loop item and a whole task",
		src: `- name: Users
  ansible.builtin.user:
    name: "{{ item }}"
  loop:
  - alice
  - bob

- name: Telnet
  ansible.builtin.package:
    name: telnet
    state: present

- name: Last
  ansible.builtin.debug:
    msg: hi
`,
		edits: []yamlEdit{
			{Kind: editDelete, Path: []any{0, "loop", 0}},
			{Kind: editDelete, Path: []any{1}},
		},
		want: `- name: Users
  ansible.builtin.user:
    name: "{{ item }}"
  loop:
  - bob

- name: Last
  ansible.builtin.debug:
    msg: hi
`,
	}, {
		name:  "append tasks to an indented list",
		src:   "  - name: A\n    ansible.builtin.debug: {msg: a}\n# end\n",
		edits: []yamlEdit{{Kind: editAppend, Path: nil, Text: "- name: B\n  ansible.builtin.package:\n    name: htop\n"}},
		want:  "  - name: A\n    ansible.builtin.debug: {msg: a}\n  - name: B\n    ansible.builtin.package:\n      name: htop\n# end\n",
	}, {
		name:  "append a key to a vars file without a final line break",
		src:   "---\napp_port: 80",
		edits: []yamlEdit{{Kind: editAppend, Text: "app_user: www\n"}},
		want:  "---\napp_port: 80\napp_user: www\n",
	}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := applyYAMLEdits([]byte(c.src), c.edits)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestYAMLEditRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		src  string
		edit yamlEdit
	}{
		"an indented block":             {"msg: |2\n  hello\n", yamlEdit{Kind: editReplace, Path: []any{"msg"}, Value: "x"}},
		"two lines in a one-line value": {"msg: hello\n", yamlEdit{Kind: editReplace, Path: []any{"msg"}, Value: "x\ny"}},
		"a flow list item":              {"name: [a, b]\n", yamlEdit{Kind: editDelete, Path: []any{"name", 0}}},
		"a value on 2 lines":            {"msg: hello\n  world\n", yamlEdit{Kind: editReplace, Path: []any{"msg"}, Value: "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := applyYAMLEdits([]byte(c.src), []yamlEdit{c.edit}); !errors.Is(err, errNotEditable) {
				t.Errorf("got %v, want errNotEditable", err)
			}
		})
	}
}

// An edit whose splice lands elsewhere than the parse after the edit
// expects is refused: with a key written twice, the splice changes one
// and the check reads the change at the other.
func TestYAMLEditRefusedByTheCheck(t *testing.T) {
	src := "a: 1\nb: 2\na: 3\n"
	out, err := applyYAMLEdits([]byte(src), []yamlEdit{{Kind: editReplace, Path: []any{"a"}, Value: "9"}})
	if err == nil {
		t.Errorf("the edit passed the check:\n%s", out)
	}
}

// A splice that changes more than its value is caught by the parse
// after the edit.
func TestYAMLEditVerifies(t *testing.T) {
	src := []byte("a: 1\nb: 2\n")
	want := project(mustParse(t, src))
	if err := verifyYAMLEdits(mustParse(t, src), []byte("a: 1\nb: 3\n"), nil); err == nil {
		t.Error("a change of another value passed the check")
	}
	if err := verifyYAMLEdits(mustParse(t, src), []byte("a: 1 # note\nb: 2\n"), nil); err != nil {
		t.Errorf("a comment-only difference failed the check: %v (%v)", err, want)
	}
}

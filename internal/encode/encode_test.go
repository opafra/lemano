// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package encode

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestUnversionedHasNoFormatVersion(t *testing.T) {
	for _, format := range []string{JSON, YAML} {
		var b bytes.Buffer
		if err := Unversioned(&b, format, map[string]string{"apiVersion": "x/v1"}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(b.String(), "formatVersion") || !strings.Contains(b.String(), "apiVersion") {
			t.Errorf("%s: %q", format, b.String())
		}
	}
}

func TestObjectCarriesFormatVersionFirst(t *testing.T) {
	type doc struct {
		Name  string `json:"name"`
		Items []int  `json:"items"`
	}
	var b bytes.Buffer
	if err := Object(&b, JSON, doc{Name: "web-07", Items: []int{1}}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.String(), "{\n  \"formatVersion\": \""+FormatVersion+"\",\n  \"name\": \"web-07\"") {
		t.Errorf("formatVersion is not the first member:\n%s", b.String())
	}
	var back map[string]any
	if err := json.Unmarshal(b.Bytes(), &back); err != nil || back["formatVersion"] != FormatVersion {
		t.Errorf("formatVersion = %v (%v)", back["formatVersion"], err)
	}

	b.Reset()
	if err := Object(&b, YAML, doc{Name: "web-07"}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.String(), "formatVersion: \""+FormatVersion+"\"\nname: web-07\n") {
		t.Errorf("yaml:\n%s", b.String())
	}
}

func TestObjectKeepsAFormatVersionOfItsOwn(t *testing.T) {
	type doc struct {
		FormatVersion string `json:"formatVersion"`
		Name          string `json:"name"`
	}
	var b bytes.Buffer
	if err := Object(&b, JSON, doc{FormatVersion: "2.3", Name: "x"}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(b.String(), "formatVersion") != 1 || !strings.Contains(b.String(), `"formatVersion": "2.3"`) {
		t.Errorf("own formatVersion not kept:\n%s", b.String())
	}
}

func TestObjectEmptyObjectAndNonObjects(t *testing.T) {
	var b bytes.Buffer
	if err := Object(&b, JSON, struct{}{}); err != nil {
		t.Fatal(err)
	}
	if b.String() != "{\n  \"formatVersion\": \""+FormatVersion+"\"\n}\n" {
		t.Errorf("empty object:\n%s", b.String())
	}
	// A shape that cannot take the member is refused, never printed
	// without a version.
	for _, v := range []any{[]string{"a"}, "text", nil, 3} {
		b.Reset()
		if err := Object(&b, JSON, v); err == nil || b.Len() != 0 {
			t.Errorf("%#v: err %v, output %q; want a refusal and no output", v, err, b.String())
		}
	}
}

func TestWriteError(t *testing.T) {
	var b bytes.Buffer
	if err := WriteError(&b, ErrorBody{Reason: "LockHeld", ExitCode: 5, Message: "web1 is locked", Hint: "unlock it", Target: "web1"}); err != nil {
		t.Fatal(err)
	}
	want := `{"formatVersion":"1.0","error":{"reason":"LockHeld","exitCode":5,"message":"web1 is locked","hint":"unlock it","target":"web1"}}` + "\n"
	if b.String() != want {
		t.Errorf("got  %s\nwant %s", b.String(), want)
	}
	b.Reset()
	if err := WriteError(&b, ErrorBody{Reason: "Invalid", ExitCode: 2, Message: "bad \"flag\"\n"}); err != nil {
		t.Fatal(err)
	}
	if strings.Count(b.String(), "\n") != 1 || strings.Contains(b.String(), `"hint"`) || strings.Contains(b.String(), `"target"`) {
		t.Errorf("one line, empty hint and target left out:\n%s", b.String())
	}
}

func TestWantsJSON(t *testing.T) {
	for _, tt := range []struct {
		args []string
		want bool
	}{
		{[]string{"target", "list", "-o", "json"}, true},
		{[]string{"target", "list", "-ojson"}, true},
		{[]string{"target", "list", "-o=json"}, true},
		{[]string{"target", "list", "--output", "json"}, true},
		{[]string{"target", "list", "--output=json"}, true},
		{[]string{"--frobnicate", "-o", "json"}, true},
		{[]string{"target", "list", "-o", "yaml"}, false},
		{[]string{"target", "list"}, false},
		{[]string{"-o"}, false},
		{[]string{"secret", "set", "x", "--", "-o", "json"}, false},
	} {
		if got := WantsJSON(tt.args); got != tt.want {
			t.Errorf("%v: %v, want %v", tt.args, got, tt.want)
		}
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"web-07": "web-07", "/etc/ssh/sshd_config": "/etc/ssh/sshd_config", "--to=3": "--to=3",
		"": "''", "a b": "'a b'", "it's": `'it'\''s'`, "$HOME": "'$HOME'",
	} {
		if got := ShellQuote(in); got != want {
			t.Errorf("ShellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

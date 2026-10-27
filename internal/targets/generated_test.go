// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestIsGenerated(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
		want bool
	}{
		{"marker", GeneratedMarker + "\n---\n", true},
		{"marker with CRLF", GeneratedMarker + "\r\nx\n", true},
		{"marker alone", GeneratedMarker, true},
		{"empty", "", false},
		{"marker on the second line", "# x\n" + GeneratedMarker + "\n", false},
		{"marker with more text", GeneratedMarker + " edited\n", false},
		{"marker indented", " " + GeneratedMarker + "\n", false},
	} {
		if got := IsGenerated([]byte(tc.data)); got != tc.want {
			t.Errorf("%s: IsGenerated = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestImportedLabelPrefixIsReserved(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hosts.yaml")
	doc := metaDoc("  labels:", "    env: prod", "    ansible.lemano.web: \"true\"")

	_, err := Parse(file, []byte(doc))
	if err == nil {
		t.Fatal("a hand-written file may declare an imported label")
	}
	msg := err.Error()
	if !strings.Contains(msg, `metadata.labels["ansible.lemano.web"]`) || !strings.Contains(msg, "reserved") {
		t.Errorf("error does not name the label and the rule: %v", err)
	}
	if !strings.Contains(msg, "hosts.yaml:7:") {
		t.Errorf("error is not placed at the label's line: %v", err)
	}

	got, err := Parse(file, []byte(GeneratedMarker+"\n---\n"+doc))
	if err != nil {
		t.Fatalf("a generated file was refused: %v", err)
	}
	if got[0].Labels["ansible.lemano.web"] != "true" {
		t.Errorf("labels = %v", got[0].Labels)
	}

	// Labels that only look similar stay free.
	if _, err := Parse(file, []byte(metaDoc("  labels:", "    ansible.lemano: x", "    ansible: x", "    ansible-lemano.web: x"))); err != nil {
		t.Errorf("a label outside the prefix was refused: %v", err)
	}
}

func TestImportedLabel(t *testing.T) {
	for _, tc := range [][2]string{
		{"web", "ansible.lemano.web"},
		{"eu-west.1", "ansible.lemano.eu-west.1"},
		{"Db_Primary", "ansible.lemano.Db_Primary"},
		{strings.Repeat("a", 48), "ansible.lemano." + strings.Repeat("a", 48)},
	} {
		group, want := tc[0], tc[1]
		got, err := ImportedLabel(group)
		if err != nil || got != want {
			t.Errorf("ImportedLabel(%q) = %q, %v; want %q", group, got, err, want)
		}
		// What it accepts, the loader accepts.
		if _, err := Parse(filepath.Join(t.TempDir(), "x.yaml"), []byte(GeneratedMarker+"\n"+metaDoc("  labels:", "    "+got+": \"true\""))); err != nil {
			t.Errorf("the loader refuses %q: %v", got, err)
		}
	}
	for _, group := range []string{"", "legacy_", "web servers", "a/b", "b:c", strings.Repeat("a", 49), "ünï", "web-", "host"} {
		if got, err := ImportedLabel(group); err == nil {
			t.Errorf("ImportedLabel(%q) = %q, want an error", group, got)
		}
	}
}

func TestValidNameAgreesWithTheLoader(t *testing.T) {
	file := filepath.Join(t.TempDir(), "x.yaml")
	for _, name := range []string{"web-01", "a", "a--b", "a.b", "a-.b", "0", "-a", "a-", ".a", "a.", "Web", "a_b", "a b", "", strings.Repeat("a", 253), strings.Repeat("a", 254), "é"} {
		doc := lines(apiLine, kindLine, "metadata:", "  name: "+strconv.Quote(name), "spec:", "  connector:", "    type: ssh", "    host: h")
		_, err := Parse(file, []byte(doc))
		if got := ValidName(name); got != (err == nil) {
			t.Errorf("ValidName(%q) = %v, but the loader says %v", name, got, err)
		}
	}
}

func TestValidLabelValueAndHostLabel(t *testing.T) {
	for v, want := range map[string]bool{
		"Web_01": true, "a.b-c": true, "": true, "-a": false, "a ": false, "a/b": false, strings.Repeat("a", 64): false,
	} {
		if got := ValidLabelValue(v); got != want {
			t.Errorf("ValidLabelValue(%q) = %v, want %v", v, got, want)
		}
	}
	// The host label is reserved like the others, and a generated file may declare it.
	doc := metaDoc("  labels:", "    "+ImportedHostLabel+": Web_01")
	file := filepath.Join(t.TempDir(), "x.yaml")
	if _, err := Parse(file, []byte(doc)); err == nil {
		t.Error("a hand-written file declared " + ImportedHostLabel)
	}
	if _, err := Parse(file, []byte(GeneratedMarker+"\n"+doc)); err != nil {
		t.Errorf("a generated file was refused: %v", err)
	}
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b.yaml", "a.yml", "notes.txt", "sub/c.yaml", ".hidden/d.yaml"} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Files(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	var rel []string
	for _, f := range got {
		r, _ := filepath.Rel(dir, f)
		rel = append(rel, filepath.ToSlash(r))
	}
	if want := []string{"a.yml", "b.yaml", "sub/c.yaml"}; !slices.Equal(rel, want) {
		t.Errorf("Files = %v, want %v", rel, want)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/targets"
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

// The marker and the labels the import writes are what the loader
// recognises as a generated file's, and reserves.
func TestTheLoaderAcceptsWhatTheImportWrites(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "hosts.yaml")
	doc := GeneratedMarker + "\n---\napiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: web\n  labels:\n    " + ImportedHostLabel + ": Web_01\n    " + ImportedLabelPrefix + "web: \"true\"\nspec:\n  connector:\n    type: ssh\n    host: h\n"
	if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := targets.Load(t.Context(), file)
	if err != nil || len(got) != 1 || got[0].Labels[ImportedLabelPrefix+"web"] != "true" {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	hand := strings.TrimPrefix(doc, GeneratedMarker+"\n")
	if _, err := targets.Parse(file, []byte(hand)); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Errorf("a hand-written file declared the labels: %v", err)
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
	}
	for _, group := range []string{"", "legacy_", "web servers", "a/b", "b:c", strings.Repeat("a", 49), "ünï", "web-", "host"} {
		if got, err := ImportedLabel(group); err == nil {
			t.Errorf("ImportedLabel(%q) = %q, want an error", group, got)
		}
	}
}

func TestRefRoundTrip(t *testing.T) {
	for _, inv := range [][]string{
		nil,
		{"hosts.yml"},
		{"../inventories/prod/hosts.yml", "/abs/dir"},
		{"a b", "x&y=z", "100%", "a+b", "é", "web,db,", "~/inv", "a#b?c"},
	} {
		for _, cfg := range []string{"", "../ansible/ansible.cfg", "/etc/ansible/a b&c.cfg"} {
			in := Ref{Host: "Web_01.eu", Inventories: inv, Config: cfg}
			out, err := ParseRef(in.String())
			if err != nil || !reflect.DeepEqual(out, in) {
				t.Errorf("%q parsed as %+v, %v; want %+v", in.String(), out, err, in)
			}
		}
		in := Ref{Host: "Web_01.eu", Inventories: inv}
		if strings.ContainsAny(strings.TrimPrefix(in.String(), "ansible://"), " #\t\n") {
			t.Errorf("%q has a character that needed encoding", in.String())
		}
	}
}

func TestParseRef(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Ref
		ok   bool
	}{
		{"ansible://web-01", Ref{Host: "web-01"}, true},
		{"ansible://Web_01.eu", Ref{Host: "Web_01.eu"}, true},
		{"ansible://web?inventory=hosts.yml", Ref{Host: "web", Inventories: []string{"hosts.yml"}}, true},
		{"ansible://web?inventory=a/b.yml&inventory=%2Fetc%2Fhosts%20x", Ref{Host: "web", Inventories: []string{"a/b.yml", "/etc/hosts x"}}, true},
		{"ansible://web?inventory=a%2Bb%26c%3Dd%25", Ref{Host: "web", Inventories: []string{"a+b&c=d%"}}, true},
		{"ansible://web?config=ansible.cfg&inventory=h", Ref{Host: "web", Config: "ansible.cfg", Inventories: []string{"h"}}, true},
		{"ansible://web?inventory=h&config=%2Fa%2Fb%20c.cfg", Ref{Host: "web", Config: "/a/b c.cfg", Inventories: []string{"h"}}, true},
		{"ansible://web?config=a&config=b", Ref{}, false},
		{"ansible://web?config=", Ref{}, false},
		{"ansible://web?config=~/ansible.cfg", Ref{}, false},
		{"ansible://", Ref{}, false},
		{"ansible://a:b", Ref{}, false},
		{"ansible://a,b", Ref{}, false},
		{"ansible://a*", Ref{}, false},
		{"ansible://web?", Ref{}, false},
		{"ansible://web?inventory=", Ref{}, false},
		{"ansible://web?inv=x", Ref{}, false},
		{"ansible://web?inventory=x&", Ref{}, false},
		{"ansible://web?inventory=%zz", Ref{}, false},
		{"ansible://web?inventory=%2", Ref{}, false},
		{"ansible://web?inventory=%0A", Ref{}, false},
		{"vault://web", Ref{}, false},
	} {
		got, err := ParseRef(tc.in)
		if (err == nil) != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseRef(%q) = %+v, %v", tc.in, got, err)
		}
	}
}

func TestRefErrorsDoNotRepeatTheInput(t *testing.T) {
	for _, in := range []string{"ansible://p4ss:w0rd", "ansible://h?inventory=%zzp4ss", "ansible://h?p4ss=x"} {
		_, err := ParseRef(in)
		if err == nil || strings.Contains(err.Error(), "p4ss") {
			t.Errorf("ParseRef(%q) error = %v", in, err)
		}
	}
}

func TestResolveReadsRelativePathsAgainstTheTargetFileFolder(t *testing.T) {
	dir := t.TempDir()
	ref := Ref{
		Host:        "Web_01",
		Config:      "../ansible.cfg",
		Inventories: []string{"../inv/hosts.yml", "/abs/hosts", "~/inv", "a.example.com,b.example.com,"},
	}
	got := ref.Resolve(dir)
	want := Ref{
		Host:        "Web_01",
		Config:      filepath.Join(dir, "..", "ansible.cfg"),
		Inventories: []string{filepath.Join(dir, "..", "inv", "hosts.yml"), "/abs/hosts", "~/inv", "a.example.com,b.example.com,"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Resolve = %+v, want %+v", got, want)
	}
	if same := ref.Resolve(""); !reflect.DeepEqual(same, ref) {
		t.Errorf("Resolve(\"\") = %+v, want the reference as it is", same)
	}
}

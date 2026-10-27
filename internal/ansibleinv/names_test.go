// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/targets"
)

func TestBaseName(t *testing.T) {
	for in, want := range map[string]string{
		"web-01":      "web-01",
		"a--b":        "a--b", // valid, so never changed
		"a-.b":        "a-.b",
		"Web_01":      "web-01",
		"My Host":     "my-host",
		"__a__":       "a",
		"a__b":        "a-b",
		"a -_ b":      "a-b",
		"-a-":         "a",
		".a.":         "a",
		"Ünï.x":       "n-.x",
		"srv:2222":    "srv-2222",
		"WEB.EXAMPLE": "web.example",
		"é":           fallbackName,
		"---":         fallbackName,
		"":            fallbackName,
	} {
		got, empty := baseName(in)
		if got != want || empty != (want == fallbackName && in != fallbackName) {
			t.Errorf("baseName(%q) = %q (empty %v), want %q", in, got, empty, want)
		}
		if !targets.ValidName(got) {
			t.Errorf("baseName(%q) = %q is not a valid target name", in, got)
		}
	}
	long, _ := baseName(strings.Repeat("A", 300))
	if long != strings.Repeat("a", maxNameLength) {
		t.Errorf("a long name: %d bytes", len(long))
	}
	trimmed, _ := baseName(strings.Repeat("a", 252) + "_zz")
	if !targets.ValidName(trimmed) || len(trimmed) > maxNameLength {
		t.Errorf("a long name that ends in a separator when cut: %q", trimmed)
	}
}

func TestMapNamesKeepsValidNamesAndSuffixesCollisions(t *testing.T) {
	got := mapNames([]string{"web_01", "WEB-01", "web-01", "Web_Odd.Name", "db-01", "My Host"})
	want := map[string]nameMap{
		"web-01":       {name: "web-01"},
		"db-01":        {name: "db-01"},
		"Web_Odd.Name": {name: "web-odd.name", reason: "made a valid target name"},
		"My Host":      {name: "my-host", reason: "made a valid target name"},
		// The hash is that of the inventory name itself, so it is the same
		// whatever else is in the inventory.
		"web_01": {name: "web-01-1bcc", reason: "another inventory name maps to the same target name: a hash of this one is added"},
		"WEB-01": {name: "web-01-859d", reason: "another inventory name maps to the same target name: a hash of this one is added"},
	}
	if diff := cmp.Diff(want, got, cmp.AllowUnexported(nameMap{})); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
	// The valid name is not renamed because a name that sorts before it maps
	// onto it.
	if got["web-01"].reason != "" {
		t.Errorf("web-01 was changed: %+v", got["web-01"])
	}
}

func TestMapNamesBothInvalid(t *testing.T) {
	// Neither is valid: the first in sorted order keeps the plain name.
	got := mapNames([]string{"Web 01", "web_01"})
	if got["Web 01"].name != "web-01" || got["Web 01"].reason != "made a valid target name" {
		t.Errorf("Web 01 = %+v", got["Web 01"])
	}
	if !strings.HasPrefix(got["web_01"].name, "web-01-") || len(got["web_01"].name) != len("web-01-")+4 {
		t.Errorf("web_01 = %+v", got["web_01"])
	}
}

func TestMapNamesAreStable(t *testing.T) {
	names := []string{"A_1", "a-1", "a.1", "A 1", "a_1", "A-1", "é", "É", "ö", "---", "x", "X", "host", "Host", "HOST"}
	want := mapNames(names)
	for i := range 2 * len(names) {
		shuffled := append(append([]string(nil), names[i%len(names):]...), names[:i%len(names)]...)
		if i >= len(names) {
			slices.Reverse(shuffled)
		}
		if diff := cmp.Diff(want, mapNames(shuffled), cmp.AllowUnexported(nameMap{})); diff != "" {
			t.Fatalf("the mapping depends on the order of the names (-want +got):\n%s", diff)
		}
	}
	seen := map[string]string{}
	for orig, m := range want {
		if !targets.ValidName(m.name) {
			t.Errorf("%q -> %q is not valid", orig, m.name)
		}
		if other, dup := seen[m.name]; dup {
			t.Errorf("%q and %q both map to %q", orig, other, m.name)
		}
		seen[m.name] = orig
	}
}

func TestMapNamesSuffixAvoidsAnExistingName(t *testing.T) {
	// A host is already called what web_01's hash would make of it.
	got := mapNames([]string{"web-01", "web_01", "web-01-1bcc"})
	if got["web-01-1bcc"].name != "web-01-1bcc" {
		t.Errorf("a valid name was changed: %+v", got["web-01-1bcc"])
	}
	n := got["web_01"].name
	if n == "web-01-1bcc" || !strings.HasPrefix(n, "web-01-1bcc") || len(n) != len("web-01-")+6 || !targets.ValidName(n) {
		t.Errorf("web_01 = %q", n)
	}
}

func TestMapNamesLongCollisionsFit(t *testing.T) {
	a := strings.Repeat("a", 300)
	b := strings.Repeat("A", 300)
	got := mapNames([]string{a, b})
	if len(got[a].name) > maxNameLength || len(got[b].name) > maxNameLength || got[a].name == got[b].name {
		t.Errorf("names %d and %d bytes: equal %v", len(got[a].name), len(got[b].name), got[a].name == got[b].name)
	}
	for _, m := range got {
		if !targets.ValidName(m.name) {
			t.Errorf("%q is not valid", m.name)
		}
	}
}

func TestMapNamesNothingKept(t *testing.T) {
	got := mapNames([]string{"é", "ö"})
	if got["é"].name != fallbackName || got["é"].reason != "no character of the name can be in a target name" {
		t.Errorf("é = %+v", got["é"])
	}
	if got["ö"].name == fallbackName || !strings.HasPrefix(got["ö"].name, fallbackName+"-") {
		t.Errorf("ö = %+v", got["ö"])
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// listJSON is the output of ansible-inventory --list (ansible-core 2.21.5)
// for testdata/hosts.ini. The passwords in it are dummies.
func listJSON(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/list.json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fixtureInventory(t *testing.T) *Inventory {
	t.Helper()
	inv, err := Parse(bytes.NewReader(listJSON(t)))
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func TestParseRealOutput(t *testing.T) {
	inv := fixtureInventory(t)

	// A host with no variable of its own has no entry in _meta.hostvars,
	// and is still a host.
	want := []string{"Odd_Name.example", "app-01", "bare-01", "db-01", "old-01", "tmpl-01", "web-01", "web-02", "win-01"}
	if got := inv.HostNames(); !slices.Equal(got, want) {
		t.Errorf("hosts = %v, want %v", got, want)
	}
	if v := inv.Hosts["bare-01"]; v == nil || len(v) != 0 {
		t.Errorf("bare-01 variables = %v, want an empty map", v)
	}
	if got := inv.Hosts["web-01"]["ansible_port"]; got != json.Number("2222") {
		t.Errorf("ansible_port = %#v, want the exact number 2222", got)
	}
	if got := inv.Hosts["db-01"]["ansible_user"]; got != "dbadmin" {
		t.Errorf("a group variable did not reach the host: ansible_user = %v", got)
	}
	if g := inv.Groups["internal"]; !slices.Equal(g.Children, []string{"web", "db"}) || len(g.Hosts) != 0 {
		t.Errorf("internal = %+v", g)
	}
	if g := inv.Groups["web"]; !slices.Equal(g.Hosts, []string{"web-01", "web-02"}) {
		t.Errorf("web = %+v", g)
	}
}

func TestParseErrors(t *testing.T) {
	const pw = "hunter2-do-not-leak"
	for _, tc := range []struct {
		name string
		in   string
		want string
	}{
		{"not JSON", "ansible_password=" + pw, "invalid JSON at byte"},
		{"truncated", `{"_meta": {"hostvars": {"a": {"ansible_password": "` + pw, "ends too soon"},
		{"syntax error after a secret", `{"_meta": {"hostvars": {"a": {"ansible_password": "` + pw + `" ` + pw + `}}}}`, "invalid JSON at byte"},
		{"array", `["` + pw + `"]`, "not an object"},
		{"empty object", `{}`, "empty object"},
		{"no _meta", `{"all": {"children": ["ungrouped"]}}`, "_meta.hostvars"},
		{"group not an object", `{"_meta": {"hostvars": {}}, "web": "` + pw + `"}`, `group "web"`},
		{"hostvars not an object", `{"_meta": {"hostvars": {"a": "` + pw + `"}}}`, `host "a"`},
		{"meta not an object", `{"_meta": "` + pw + `"}`, "_meta"},
		{"export", `{"_meta": {"hostvars": {}}, "web": {"hosts": ["a"], "vars": {"ansible_password": "` + pw + `"}}}`, "--export"},
	} {
		_, err := Parse(strings.NewReader(tc.in))
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q does not contain %q", tc.name, err, tc.want)
		}
		if strings.Contains(err.Error(), pw) || strings.Contains(err.Error(), "hunter") {
			t.Errorf("%s: error repeats the document: %v", tc.name, err)
		}
		if !errors.Is(err, ErrInventory) && !strings.Contains(err.Error(), "read the inventory") {
			t.Errorf("%s: error is not ErrInventory: %v", tc.name, err)
		}
	}
}

func TestParseSizeLimit(t *testing.T) {
	big := bytes.Repeat([]byte(" "), MaxInventorySize+1)
	if _, err := Parse(bytes.NewReader(big)); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a document over the limit gave %v", err)
	}
}

func FuzzParse(f *testing.F) {
	f.Add(`{"_meta":{"hostvars":{"a":{"ansible_port":22}}},"all":{"children":["ungrouped"]},"ungrouped":{"hosts":["a"]}}`)
	f.Add(`{"_meta":{"hostvars":{}}}`)
	f.Add(`[`)
	f.Fuzz(func(t *testing.T, in string) {
		inv, err := Parse(strings.NewReader(in))
		if err == nil && inv == nil {
			t.Fatal("no inventory and no error")
		}
	})
}

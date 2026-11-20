// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/targets"
)

func TestConvertConnectTimeout(t *testing.T) {
	const fromConfig = "timeout of the Ansible configuration is used: the inventory does not set it"
	for _, tc := range []struct {
		name  string
		vals  map[string]any
		want  int
		notes []string
	}{
		{"nothing set", map[string]any{}, 0, nil},
		{"Ansible's default is Lemano's", map[string]any{"config_timeout": json.Number("10")}, 0, nil},
		{"configuration", map[string]any{"config_timeout": json.Number("60")}, 60, []string{fromConfig}},
		{"configuration as text", map[string]any{"config_timeout": "45"}, 45, []string{fromConfig}},
		{"variable", map[string]any{"ansible_ssh_timeout": json.Number("30"), "config_timeout": json.Number("10")}, 30, nil},
		{"variable wins", map[string]any{"ansible_ssh_timeout": json.Number("30"), "config_timeout": json.Number("60")}, 30, nil},
		{"variable at the default wins", map[string]any{"ansible_ssh_timeout": json.Number("10"), "config_timeout": json.Number("60")}, 0, nil},
		{"variable as text", map[string]any{"ansible_ssh_timeout": "20"}, 20, nil},
		{"an empty answer is not a setting", map[string]any{"config_timeout": []any{}}, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := mustConvert(t, evaluated(tc.vals))
			if len(res.Hosts) != 1 {
				t.Fatalf("skipped = %+v", res.Skipped)
			}
			h := res.Hosts[0]
			if h.ConnectTimeout != tc.want {
				t.Errorf("ConnectTimeout = %d, want %d", h.ConnectTimeout, tc.want)
			}
			if len(h.Notes) != len(tc.notes) || (len(tc.notes) > 0 && h.Notes[0] != tc.notes[0]) {
				t.Errorf("notes = %q, want %q", h.Notes, tc.notes)
			}
		})
	}
}

func TestConvertConnectTimeoutInvalid(t *testing.T) {
	for _, tc := range []struct {
		name string
		vals map[string]any
		want string
	}{
		{"variable not a number", map[string]any{"ansible_ssh_timeout": "soon"}, "ansible_ssh_timeout is not a whole number of seconds"},
		{"variable zero", map[string]any{"ansible_ssh_timeout": json.Number("0")}, "ansible_ssh_timeout is not a whole number of seconds"},
		{"variable negative", map[string]any{"ansible_ssh_timeout": "-5"}, "ansible_ssh_timeout is not a whole number of seconds"},
		{"variable fractional", map[string]any{"ansible_ssh_timeout": "2.5"}, "ansible_ssh_timeout is not a whole number of seconds"},
		{"variable too large", map[string]any{"ansible_ssh_timeout": "99999999999999"}, "ansible_ssh_timeout is not a whole number of seconds"},
		{"variable a map", map[string]any{"ansible_ssh_timeout": map[string]any{"a": "b"}}, "ansible_ssh_timeout is not a text value"},
		{"configuration zero", map[string]any{"config_timeout": json.Number("0")}, "timeout of the Ansible configuration is not a whole number of seconds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := mustConvert(t, evaluated(tc.vals))
			s := skipOf(res, "h")
			if len(res.Hosts) != 0 || s.Kind != SkipFailed || !strings.Contains(s.Reason, tc.want) {
				t.Fatalf("hosts = %+v, skipped = %+v; want a skip with %q", res.Hosts, res.Skipped, tc.want)
			}
		})
	}
}

func TestConnectTimeoutOnlyFromAnsible(t *testing.T) {
	// A saved output has no configuration to ask, so only the variable counts.
	inv := &Inventory{Hosts: map[string]map[string]any{"h": {"config_timeout": json.Number("60")}}, Groups: map[string]Group{}}
	if h := hostByName(mustConvert(t, inv), "h"); h == nil || h.ConnectTimeout != 0 {
		t.Errorf("a saved output used a configuration: %+v", h)
	}
	inv = &Inventory{Hosts: map[string]map[string]any{"h": {"ansible_ssh_timeout": json.Number("60")}}, Groups: map[string]Group{}}
	if h := hostByName(mustConvert(t, inv), "h"); h == nil || h.ConnectTimeout != 60 {
		t.Errorf("a saved output's variable was not read: %+v", h)
	}
}

func TestRenderWritesConnectTimeoutOnlyWhenItDiffers(t *testing.T) {
	plain, err := renderHost(&Host{Name: "h", Inventory: "h", Address: "h"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain, "timeouts") {
		t.Errorf("a default timeout is written:\n%s", plain)
	}
	text, err := renderHost(&Host{Name: "h", Inventory: "h", Address: "h", ConnectTimeout: 90})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "timeouts:\n      connect: 1m30s\n") || strings.Contains(text, "command") {
		t.Errorf("document:\n%s", text)
	}
	parsed, err := targets.Parse("import.yaml", []byte(GeneratedMarker+"\n---\n"+text))
	if err != nil || len(parsed) != 1 {
		t.Fatalf("the document does not read back: %v", err)
	}
	if got := parsed[0].Connector.Timeouts.Connect; got != 90*time.Second {
		t.Errorf("connect = %v, want 1m30s", got)
	}
}

func TestReadsBackChecksConnectTimeout(t *testing.T) {
	h := &Host{Name: "h", Inventory: "h", Address: "h", ConnectTimeout: 90}
	text, err := renderHost(h)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := targets.Parse("import.yaml", []byte(GeneratedMarker+"\n---\n"+text))
	if err != nil {
		t.Fatal(err)
	}
	if !readsBack(h, parsed[0]) {
		t.Error("the target does not read back as written")
	}
	h.ConnectTimeout = 0
	if readsBack(h, parsed[0]) {
		t.Error("a target with a connect limit reads back as one without")
	}
}

func TestHostSettingsCarryConnectTimeout(t *testing.T) {
	if _, ok := HostSettings(&Host{Address: "h"})["timeouts"]; ok {
		t.Error("a default timeout is in the settings")
	}
	got, _ := HostSettings(&Host{Address: "h", ConnectTimeout: 60})["timeouts"].(map[string]any)
	if got["connect"] != "1m0s" || len(got) != 1 {
		t.Errorf("timeouts = %v", got)
	}
}

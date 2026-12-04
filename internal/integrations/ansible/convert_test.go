// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

// testOptions read ~ as /home/user, a relative path from /work, and ~root as
// /root; no other user exists.
var testOptions = Options{
	Home: "/home/user",
	Cwd:  "/work",
	LookupHome: func(name string) (string, error) {
		if name == "root" {
			return "/root", nil
		}
		return "", errors.New("unknown user")
	},
}

func mustConvert(t *testing.T, inv *Inventory) *Result {
	t.Helper()
	res, err := Convert(inv, testOptions)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func hostByName(res *Result, name string) *Host {
	for i := range res.Hosts {
		if res.Hosts[i].Inventory == name {
			return &res.Hosts[i]
		}
	}
	return nil
}

func skipOf(res *Result, name string) Skip {
	for _, s := range res.Skipped {
		if s.Host == name {
			return s
		}
	}
	return Skip{}
}

func TestConvertSavedOutput(t *testing.T) {
	// The output of ansible-inventory --list as it was saved: nothing in it
	// has been evaluated.
	res := mustConvert(t, fixtureInventory(t))

	var names []string
	for _, h := range res.Hosts {
		names = append(names, h.Name)
	}
	if want := []string{"app-01", "bare-01", "db-01", "odd-name.example", "old-01", "web-01", "web-02"}; !cmp.Equal(names, want) {
		t.Errorf("imported targets = %v, want %v", names, want)
	}

	const proxy = "ssh -W %h:%p -q jump@bastion.example.com"
	want := map[string]Host{
		"web-01": {
			Name: "web-01", Inventory: "web-01", Address: "10.0.1.11", Port: 2222, User: "deploy", KeyFile: "/home/user/.ssh/web_key",
			ProxyCommand: proxy, Groups: []string{"eu-west.1", "internal", "web"},
		},
		"web-02": {
			Name: "web-02", Inventory: "web-02", Address: "10.0.1.12", ProxyCommand: proxy, PrivilegeUser: true,
			Groups: []string{"internal", "web"},
			Notes:  []string{"ansible_become_method is doas: the privilege is user, because lemano escalates with sudo -n only"},
		},
		"db-01": {
			Name: "db-01", Inventory: "db-01", Address: "10.0.2.21", User: "dbadmin", ProxyCommand: proxy, PrivilegeUser: true,
			Groups: []string{"db", "db_primary", "internal"},
			Notes:  []string{"ansible_become_method is su: the privilege is user, because lemano escalates with sudo -n only"},
		},
		"app-01":  {Name: "app-01", Inventory: "app-01", Address: "10.0.4.1", ProxyJump: "ops@jump.example.com:2200", Groups: []string{"edge"}},
		"bare-01": {Name: "bare-01", Inventory: "bare-01", Address: "bare-01"},
		"old-01":  {Name: "old-01", Inventory: "old-01", Address: "10.0.9.9"},
		// Its name is not a target name: it is made one, and kept in a label.
		"Odd_Name.example": {
			Name: "odd-name.example", Inventory: "Odd_Name.example", Address: "Odd_Name.example", HostLabel: true, Groups: []string{"edge"},
		},
	}
	for name, w := range want {
		got := hostByName(res, name)
		if got == nil {
			t.Errorf("%s was not imported", name)
			continue
		}
		if diff := cmp.Diff(w, *got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
	}
	if len(res.Renames) != 1 || res.Renames[0] != (Rename{Inventory: "Odd_Name.example", Name: "odd-name.example", Reason: "made a valid target name", Label: true}) {
		t.Errorf("renames = %+v", res.Renames)
	}

	// A host that is not SSH is not a target. A template cannot be rendered
	// without Ansible: the host is listed, not guessed.
	if s := skipOf(res, "win-01"); s.Kind != SkipNotSSH || s.Reason != "ansible_connection is winrm, not SSH" || s.Name != "win-01" {
		t.Errorf("win-01: %+v", s)
	}
	if s := skipOf(res, "tmpl-01"); s.Kind != SkipFailed || !strings.Contains(s.Reason, "ansible_host is a template") || !strings.Contains(s.Reason, "run the import on a machine with Ansible installed") {
		t.Errorf("tmpl-01: %+v", s)
	}
	if len(res.Skipped) != 2 {
		t.Errorf("skipped = %+v", res.Skipped)
	}
	if len(res.BadGroups) != 1 || res.BadGroups[0].Group != "legacy_" || res.BadGroups[0].Hosts != 1 ||
		!strings.Contains(res.BadGroups[0].Reason, "end with a letter") {
		t.Errorf("bad groups = %+v", res.BadGroups)
	}
}

func TestConvertEvaluatedInventory(t *testing.T) {
	// testdata/rich: what ansible-core 2.21.5 printed for an inventory with
	// vault-encrypted values, templates, and the other cases.
	inv := richInventory(t)
	inv.Values, inv.Failed = parseAdHoc(richOutput(t))
	inv.Evaluated = true
	res := mustConvert(t, inv)

	want := map[string]Host{
		"v-01":    {Name: "v-01", Inventory: "v-01", Address: "192.0.2.1", User: "vaulted-user", Groups: []string{"vaulted_users"}},
		"k-01":    {Name: "k-01", Inventory: "k-01", Address: "192.0.2.3", KeyFile: "/keys/vaulted_key", Groups: []string{"vaulted_keys"}},
		"t-01":    {Name: "t-01", Inventory: "t-01", Address: "t-01.example.invalid", Port: 2022, ProxyJump: "ops@jump.example.invalid:2200", Groups: []string{"templated"}},
		"t-02":    {Name: "t-02", Inventory: "t-02", Address: "192.0.2.5", User: "ops", ProxyJump: "ops@jump.example.invalid:2200", Groups: []string{"templated"}},
		"home-01": {Name: "home-01", Inventory: "home-01", Address: "192.0.2.18", KeyFile: "/root/.ssh/id_rich", Groups: []string{"misc"}},
		"b-02": {
			Name: "b-02", Inventory: "b-02", Address: "192.0.2.7", PrivilegeUser: true, Groups: []string{"flags"},
			Notes: []string{"ansible_become is false: the privilege is user, because lemano escalates with sudo -n only when it is on"},
		},
		"b-01": {
			Name: "b-01", Inventory: "b-01", Address: "192.0.2.6", PrivilegeUser: true, Groups: []string{"flags"},
			Notes: []string{
				"ansible_become is false: the privilege is user, because lemano escalates with sudo -n only when it is on",
				"ansible_become_method is su: the privilege is user, because lemano escalates with sudo -n only",
			},
		},
		// The command holds a password: the host is imported without it.
		"p-01": {
			Name: "p-01", Inventory: "p-01", Address: "192.0.2.17", Groups: []string{"misc"},
			Notes: []string{"proxyCommand is not imported: it looks like it holds a password or a token"},
		},
	}
	for name, w := range want {
		got := hostByName(res, name)
		if got == nil {
			t.Errorf("%s was not imported", name)
			continue
		}
		if diff := cmp.Diff(w, *got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
	}
	if len(res.Hosts) != 15 {
		t.Errorf("%d targets, want 15", len(res.Hosts))
	}

	for name, kind := range map[string]string{"w-01": SkipNotSSH, "l-01": SkipNotSSH, "d-01": SkipNotSSH, "x-01": SkipFailed} {
		if s := skipOf(res, name); s.Kind != kind {
			t.Errorf("%s: %+v, want kind %s", name, s, kind)
		}
	}
	// The docker connection plugin is not installed where Ansible ran, so
	// Ansible failed on it; that does not make it a failure: it is not SSH.
	if s := skipOf(res, "d-01"); s.Reason != "ansible_connection is community.docker.docker, not SSH" {
		t.Errorf("d-01: %+v", s)
	}
	if s := skipOf(res, "x-01"); !strings.Contains(s.Reason, "Ansible could not evaluate its variables") || !strings.Contains(s.Reason, "'undefined_thing' is undefined") {
		t.Errorf("x-01: %+v", s)
	}

	// Names: a valid one is never changed, the others are made valid, and the
	// colliding ones get a hash of their own name.
	renamed := map[string]string{}
	for _, r := range res.Renames {
		renamed[r.Inventory] = r.Name
	}
	wantRenamed := map[string]string{
		"My Host":      "my-host",
		"Web_Odd.Name": "web-odd.name",
		"WEB-01":       "web-01-859d",
		"web_01":       "web-01-1bcc",
	}
	if diff := cmp.Diff(wantRenamed, renamed); diff != "" {
		t.Errorf("renames (-want +got):\n%s", diff)
	}
	if h := hostByName(res, "web-01"); h == nil || h.Name != "web-01" || h.HostLabel {
		t.Errorf("web-01 = %+v", h)
	}
	if h := hostByName(res, "My Host"); h == nil || h.HostLabel || len(h.Notes) != 1 || h.Notes[0] != "inventory name: My Host" {
		t.Errorf("My Host = %+v", h)
	}
	if got := warningsOf(res, "My Host"); len(got) != 1 || !strings.HasPrefix(got[0], "name: cannot be a label value") {
		t.Errorf("My Host warnings = %q", got)
	}
	if got := warningsOf(res, "p-01"); len(got) != 2 || !strings.HasPrefix(got[0], "ProxyCommand: looks like it holds") || got[1] != "ansible_password: is set and is never stored" {
		t.Errorf("p-01 warnings = %q", got)
	}
	if len(res.BadGroups) != 1 || res.BadGroups[0].Group != "host" {
		t.Errorf("bad groups = %+v", res.BadGroups)
	}
}

func warningsOf(res *Result, host string) []string {
	var out []string
	for _, w := range res.Warnings {
		if w.Host == host {
			out = append(out, w.Variable+": "+w.Message)
		}
	}
	return out
}

func TestConvertWarnsAndNeverStoresSecrets(t *testing.T) {
	res := mustConvert(t, fixtureInventory(t))

	if got := warningsOf(res, "web-02"); len(got) != 2 ||
		!strings.HasPrefix(got[0], "StrictHostKeyChecking: ssh option ignored: Lemano always pins") ||
		got[1] != "ansible_ssh_pass: is set and is never stored" {
		t.Errorf("web-02 warnings = %q", got)
	}
	if got := warningsOf(res, "db-01"); len(got) != 2 || !strings.HasPrefix(got[1], "ansible_become_password: is set") {
		t.Errorf("db-01 warnings = %q", got)
	}

	// A skipped host gets no warning about its password: it is not imported.
	if got := warningsOf(res, "win-01"); len(got) != 0 {
		t.Errorf("win-01 warnings = %q", got)
	}

	// Nothing the import returns holds a password.
	for _, v := range []string{"dummy-not-a-secret-1", "dummy-not-a-secret-2", "dummy-not-a-secret-3"} {
		for _, text := range []any{res.Hosts, res.Skipped, res.Warnings, res.BadGroups, res.Renames} {
			b, _ := json.Marshal(text)
			if strings.Contains(string(b), v) || strings.Contains(fmt.Sprintf("%+v", text), v) {
				t.Errorf("%q reached the result: %s", v, b)
			}
		}
	}

	// The evaluated inventory too: it holds the passwords in Hosts, and the
	// result must not.
	inv := richInventory(t)
	inv.Values, inv.Failed = parseAdHoc(richOutput(t))
	inv.Evaluated = true
	rich := mustConvert(t, inv)
	for _, text := range []any{rich.Hosts, rich.Skipped, rich.Warnings, rich.BadGroups, rich.Renames} {
		b, _ := json.Marshal(text)
		if strings.Contains(string(b), "dummy-not-a-secret") || strings.Contains(fmt.Sprintf("%+v", text), "dummy-not-a-secret") {
			t.Errorf("a password reached the result: %s", b)
		}
	}
}

func TestConvertGroups(t *testing.T) {
	inv := &Inventory{
		Hosts: map[string]map[string]any{"h": {}, "lonely": {}},
		Groups: map[string]Group{
			"all":       {Children: []string{"ungrouped", "a"}},
			"ungrouped": {Hosts: []string{"lonely"}},
			"a":         {Children: []string{"b"}},
			"b":         {Hosts: []string{"h"}, Children: []string{"a"}}, // a cycle must not hang
			"c":         {Hosts: []string{"h"}},
		},
	}
	res := mustConvert(t, inv)
	if got := hostByName(res, "h").Groups; !cmp.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("h groups = %v", got)
	}
	if got := hostByName(res, "lonely").Groups; len(got) != 0 {
		t.Errorf("lonely groups = %v: all and ungrouped are not labels", got)
	}
}

func TestConvertUnfitGroupsAreReportedNotMangled(t *testing.T) {
	long := strings.Repeat("g", 49)
	inv := &Inventory{
		Hosts: map[string]map[string]any{"h1": {}, "h2": {}},
		Groups: map[string]Group{
			"web servers": {Hosts: []string{"h1", "h2"}},
			long:          {Hosts: []string{"h1"}},
			"host":        {Hosts: []string{"h2"}},
			"ok":          {Hosts: []string{"h1"}},
		},
	}
	res := mustConvert(t, inv)
	if got := hostByName(res, "h1").Groups; !cmp.Equal(got, []string{"ok"}) {
		t.Errorf("h1 groups = %v", got)
	}
	var bad []string
	for _, b := range res.BadGroups {
		bad = append(bad, fmt.Sprintf("%s=%d", b.Group, b.Hosts))
	}
	if want := []string{long + "=1", "host=1", "web servers=2"}; !cmp.Equal(bad, want) {
		t.Errorf("bad groups = %v, want %v", bad, want)
	}
}

// evaluated is an inventory of one host h that Ansible evaluated, with the
// given values.
func evaluated(vals map[string]any) *Inventory {
	return &Inventory{
		Hosts: map[string]map[string]any{"h": {}}, Groups: map[string]Group{},
		Evaluated: true, Values: map[string]map[string]any{"h": vals}, Failed: map[string]string{},
	}
}

func TestConvertVariables(t *testing.T) {
	vault := map[string]any{"__ansible_vault": "$ANSIBLE_VAULT;1.1;AES256\nxx"}
	for _, tc := range []struct {
		name string
		vars map[string]any // as ansible-inventory printed them
		skip string         // a substring of the skip reason; empty when the host is imported
		kind string
		want Host
	}{
		{"old variable names", map[string]any{
			"ansible_ssh_host": "10.1.1.1", "ansible_ssh_port": json.Number("2200"), "ansible_ssh_user": "ops",
			"ansible_private_key_file": "/keys/k",
		}, "", "", Host{Name: "h", Inventory: "h", Address: "10.1.1.1", Port: 2200, User: "ops", KeyFile: "/keys/k"}},
		{"ansible_host before ansible_ssh_host", map[string]any{
			"ansible_ssh_host": "b", "ansible_host": "a",
		}, "", "", Host{Name: "h", Inventory: "h", Address: "a"}},
		{"port as text", map[string]any{"ansible_port": "2222"}, "", "", Host{Name: "h", Inventory: "h", Address: "h", Port: 2222}},
		{"port out of range", map[string]any{"ansible_port": json.Number("70000")}, "not a port number", SkipFailed, Host{}},
		{"port not a number", map[string]any{"ansible_port": "ssh"}, "not a port number", SkipFailed, Host{}},
		{"empty user is not set", map[string]any{"ansible_user": ""}, "", "", Host{Name: "h", Inventory: "h", Address: "h"}},
		{"template in the user", map[string]any{"ansible_user": "{{ lookup('env', 'USER') }}"}, "ansible_user is a template", SkipFailed, Host{}},
		{"template in the key path", map[string]any{"ansible_ssh_private_key_file": "{{ inventory_dir }}/k"}, "template", SkipFailed, Host{}},
		{"template in the args", map[string]any{"ansible_ssh_common_args": "-J {{ jump }}"}, "ansible_ssh_common_args is a template", SkipFailed, Host{}},
		{"vault-encrypted host", map[string]any{"ansible_host": vault}, "ansible_host is vault-encrypted", SkipFailed, Host{}},
		{"list instead of text", map[string]any{"ansible_user": []any{"a"}}, "not a text value", SkipFailed, Host{}},
		{"key file with ~", map[string]any{"ansible_ssh_private_key_file": "~/.ssh/id"}, "", "", Host{Name: "h", Inventory: "h", Address: "h", KeyFile: "/home/user/.ssh/id"}},
		{"key file of another user", map[string]any{"ansible_ssh_private_key_file": "~root/.ssh/id"}, "", "", Host{Name: "h", Inventory: "h", Address: "h", KeyFile: "/root/.ssh/id"}},
		{"key file of a user that does not exist", map[string]any{"ansible_ssh_private_key_file": "~bob/.ssh/id"}, "does not exist on this machine", SkipFailed, Host{}},
		{"relative key file", map[string]any{"ansible_ssh_private_key_file": "keys/k"}, "", "", Host{
			Name: "h", Inventory: "h", Address: "h", KeyFile: "/work/keys/k",
			Notes: []string{"ansible_ssh_private_key_file is relative: read against the directory the import ran in"},
		}},
		{"connection local", map[string]any{"ansible_connection": "local"}, "ansible_connection is local, not SSH", SkipNotSSH, Host{}},
		{"connection with collection", map[string]any{"ansible_connection": "ansible.builtin.ssh"}, "", "", Host{Name: "h", Inventory: "h", Address: "h"}},
		{"connection paramiko", map[string]any{"ansible_connection": "paramiko"}, "", "", Host{Name: "h", Inventory: "h", Address: "h"}},
		{"connection smart", map[string]any{"ansible_connection": "smart"}, "", "", Host{Name: "h", Inventory: "h", Address: "h"}},
		{"connection community.docker", map[string]any{"ansible_connection": "community.docker.docker"}, "not SSH", SkipNotSSH, Host{}},
		{"become sudo", map[string]any{"ansible_become_method": "ansible.builtin.sudo"}, "", "", Host{Name: "h", Inventory: "h", Address: "h"}},
		{"become unusual", map[string]any{"ansible_become_method": "x y"}, "", "", Host{
			Name: "h", Inventory: "h", Address: "h", PrivilegeUser: true,
			Notes: []string{"ansible_become_method is an unusual value: the privilege is user, because lemano escalates with sudo -n only"},
		}},
		{"become false", map[string]any{"ansible_become": false}, "", "", Host{
			Name: "h", Inventory: "h", Address: "h", PrivilegeUser: true,
			Notes: []string{"ansible_become is false: the privilege is user, because lemano escalates with sudo -n only when it is on"},
		}},
		{"become no as text", map[string]any{"ansible_become": "No"}, "", "", Host{
			Name: "h", Inventory: "h", Address: "h", PrivilegeUser: true,
			Notes: []string{"ansible_become is false: the privilege is user, because lemano escalates with sudo -n only when it is on"},
		}},
		{"become true", map[string]any{"ansible_become": true}, "", "", Host{Name: "h", Inventory: "h", Address: "h"}},
		{"become not a boolean", map[string]any{"ansible_become": "maybe"}, "", "", Host{Name: "h", Inventory: "h", Address: "h"}},
		{"jump host in extra args", map[string]any{"ansible_ssh_extra_args": "-o ProxyJump=a@b:22"}, "", "", Host{Name: "h", Inventory: "h", Address: "h", ProxyJump: "a@b:22"}},
		{"invalid jump host", map[string]any{"ansible_ssh_extra_args": "-J -evil"}, "jump host 1", SkipFailed, Host{}},
		{"unbalanced quote", map[string]any{"ansible_ssh_common_args": "-o 'ProxyCommand=x"}, "unterminated quote", SkipFailed, Host{}},
		{"proxy command with a password", map[string]any{"ansible_ssh_common_args": "-o ProxyCommand=\"sshpass -p xyz ssh -W %h:%p gw\""}, "", "", Host{
			Name: "h", Inventory: "h", Address: "h",
			Notes: []string{"proxyCommand is not imported: it looks like it holds a password or a token"},
		}},
		{"proxy command and jump together", map[string]any{
			"ansible_ssh_common_args": "-o ProxyCommand=\"nc -X 5 -x px:1080 %h %p\"", "ansible_ssh_extra_args": "-J ops@b",
		}, "", "", Host{Name: "h", Inventory: "h", Address: "h", ProxyCommand: "nc -X 5 -x px:1080 %h %p"}},
		{"a host that is not a host", map[string]any{"ansible_host": "a b"}, "host", SkipFailed, Host{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := &Inventory{Hosts: map[string]map[string]any{"h": tc.vars}, Groups: map[string]Group{}}
			res := mustConvert(t, inv)
			if tc.skip != "" {
				if s := skipOf(res, "h"); len(res.Hosts) != 0 || !strings.Contains(s.Reason, tc.skip) || s.Kind != tc.kind {
					t.Fatalf("hosts = %+v, skipped = %+v; want a skip of kind %s with %q", res.Hosts, res.Skipped, tc.kind, tc.skip)
				}
				return
			}
			if len(res.Hosts) != 1 {
				t.Fatalf("skipped = %+v", res.Skipped)
			}
			if diff := cmp.Diff(tc.want, res.Hosts[0], cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestConvertEvaluatedValuesResolveWhatSavedOutputCannot(t *testing.T) {
	// The same variables, once Ansible has rendered them: nothing is skipped
	// for being a template or a vault value, and what Ansible computed is
	// used even when it looks like a template to a reader.
	inv := evaluated(map[string]any{
		"ansible_host": "web.example.org", "ansible_user": "ops", "ansible_port": json.Number("2022"),
		"ansible_ssh_private_key_file": "/keys/{{literal}}", "ansible_ssh_common_args": "-J ops@jump", "ansible_become": nil,
	})
	inv.Hosts["h"] = map[string]any{
		"ansible_host": "{{ x }}", "ansible_user": map[string]any{"__ansible_vault": "x"},
	}
	res := mustConvert(t, inv)
	if len(res.Hosts) != 1 {
		t.Fatalf("skipped = %+v", res.Skipped)
	}
	h := res.Hosts[0]
	if h.Address != "web.example.org" || h.User != "ops" || h.Port != 2022 || h.KeyFile != "/keys/{{literal}}" || h.ProxyJump != "ops@jump" {
		t.Errorf("host = %+v", h)
	}
}

func TestConvertAnsibleConfigurationProvidesDefaults(t *testing.T) {
	// testdata/cfg: an ansible.cfg with remote_user, private_key_file,
	// remote_port and ssh_common_args, and hosts that set some of them.
	res := mustConvert(t, evaluatedFixture(t, "cfg"))
	const common = "ssh_common_args of the Ansible configuration is used: the inventory does not set it"
	want := map[string]Host{
		"plain-01": {
			Name: "plain-01", Inventory: "plain-01", Address: "192.0.2.21", Port: 2299, User: "cfguser", KeyFile: "/home/user/.ssh/cfg_key",
			ProxyJump: "cfg@bastion.example.invalid:2200", Notes: []string{common},
		},
		// What the host sets wins, setting by setting, as in Ansible.
		"own-01": {
			Name: "own-01", Inventory: "own-01", Address: "192.0.2.23", Port: 2201, User: "hostuser", KeyFile: "/keys/host_key",
			ProxyJump: "host@hostjump.example.invalid",
		},
		// The configuration's common args come before the host's extra args
		// on ssh's command line, so its jump host wins over the host's
		// ProxyCommand, as OpenSSH uses the first.
		"cfgproxy-01": {
			Name: "cfgproxy-01", Inventory: "cfgproxy-01", Address: "192.0.2.24", Port: 2299, User: "cfguser", KeyFile: "/home/user/.ssh/cfg_key",
			ProxyJump: "cfg@bastion.example.invalid:2200", Notes: []string{common},
		},
	}
	for name, w := range want {
		got := hostByName(res, name)
		if got == nil {
			t.Errorf("%s was not imported", name)
			continue
		}
		if diff := cmp.Diff(w, *got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("%s (-want +got):\n%s", name, diff)
		}
	}
	// The options of the configuration's args that are not imported are
	// listed, by name, like the inventory's own.
	if got := warningsOf(res, "plain-01"); len(got) != 1 || !strings.HasPrefix(got[0], "ServerAliveInterval: ssh option not imported") {
		t.Errorf("plain-01 warnings = %q", got)
	}
}

func TestConvertConfigurationFallbackIsPerSetting(t *testing.T) {
	for _, tc := range []struct {
		name string
		vals map[string]any
		want Host
		skip string
	}{
		{"user from the configuration", map[string]any{"config_remote_user": "cfguser"},
			Host{Name: "h", Inventory: "h", Address: "h", User: "cfguser", Notes: []string{"remote_user of the Ansible configuration is used: the inventory does not set it"}}, ""},
		{"the inventory's user wins", map[string]any{"ansible_user": "inv", "config_remote_user": "cfg"},
			Host{Name: "h", Inventory: "h", Address: "h", User: "inv"}, ""},
		{"port and key from the configuration", map[string]any{"config_port": json.Number("2299"), "config_private_key_file": "keys/cfg"},
			Host{Name: "h", Inventory: "h", Address: "h", Port: 2299, KeyFile: "/work/keys/cfg", Notes: []string{
				"remote_port of the Ansible configuration is used: the inventory does not set it",
				"private_key_file of the Ansible configuration is used: the inventory does not set it",
				"private_key_file of the Ansible configuration is relative: read against the directory the import ran in",
			}}, ""},
		{"extra args from the configuration", map[string]any{"config_ssh_extra_args": "-J ops@jump"},
			Host{Name: "h", Inventory: "h", Address: "h", ProxyJump: "ops@jump", Notes: []string{"ssh_extra_args of the Ansible configuration is used: the inventory does not set it"}}, ""},
		{"both args", map[string]any{"ansible_ssh_common_args": "-J a@b", "config_ssh_common_args": "-J c@d", "config_ssh_extra_args": "-o ProxyCommand=nc"},
			Host{Name: "h", Inventory: "h", Address: "h", ProxyJump: "a@b", Notes: []string{"ssh_extra_args of the Ansible configuration is used: the inventory does not set it"}}, ""},
		{"an empty answer is not a setting", map[string]any{"config_remote_user": "", "config_ssh_common_args": "", "config_private_key_file": []any{}},
			Host{Name: "h", Inventory: "h", Address: "h"}, ""},
		{"a secret in the configuration's args", map[string]any{"config_ssh_common_args": "-o ProxyCommand=\"sshpass -p x ssh -W %h:%p gw\""},
			Host{Name: "h", Inventory: "h", Address: "h", Notes: []string{
				"ssh_common_args of the Ansible configuration is used: the inventory does not set it",
				"proxyCommand is not imported: it looks like it holds a password or a token",
			}}, ""},
		{"a port that is not one", map[string]any{"config_port": json.Number("70000")}, Host{}, "port of the Ansible configuration is not a port number"},
		{"args that cannot be read", map[string]any{"config_ssh_common_args": "-o 'x"}, Host{}, "ansible_ssh_common_args or ansible_ssh_extra_args: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := mustConvert(t, evaluated(tc.vals))
			if tc.skip != "" {
				if s := skipOf(res, "h"); len(res.Hosts) != 0 || s.Kind != SkipFailed || !strings.Contains(s.Reason, tc.skip) {
					t.Fatalf("hosts = %+v, skipped = %+v", res.Hosts, res.Skipped)
				}
				return
			}
			if len(res.Hosts) != 1 {
				t.Fatalf("skipped = %+v", res.Skipped)
			}
			if diff := cmp.Diff(tc.want, res.Hosts[0], cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}

	// A saved output has no configuration to ask.
	inv := &Inventory{Hosts: map[string]map[string]any{"h": {"config_remote_user": "cfg"}}, Groups: map[string]Group{}}
	if h := hostByName(mustConvert(t, inv), "h"); h == nil || h.User != "" {
		t.Errorf("a saved output used a configuration: %+v", h)
	}
}

func TestConvertRefusalsNameTheVariableAndNeverTheValue(t *testing.T) {
	const v = "hunter2-do-not-leak"
	for name, tc := range map[string]struct {
		vars map[string]any
		want string
	}{
		"user":       {map[string]any{"ansible_user": "a " + v}, "ansible_user is not a valid login"},
		"host":       {map[string]any{"ansible_host": "a b" + v}, "ansible_host is not a valid host name or address"},
		"jump host":  {map[string]any{"ansible_ssh_common_args": "-J -" + v}, "ansible_ssh_common_args or ansible_ssh_extra_args: jump host 1"},
		"quote":      {map[string]any{"ansible_ssh_extra_args": "-o '" + v}, "ansible_ssh_common_args or ansible_ssh_extra_args: "},
		"port":       {map[string]any{"ansible_port": "70000" + v}, "ansible_port is not a port number from 1 to 65535"},
		"key":        {map[string]any{"ansible_private_key_file": "~" + v + "/k"}, "ansible_private_key_file names the home directory"},
		"key as map": {map[string]any{"ansible_private_key_file": map[string]any{"x": v}}, "ansible_private_key_file is not a text value"},
	} {
		t.Run(name, func(t *testing.T) {
			res := mustConvert(t, &Inventory{Hosts: map[string]map[string]any{"h": tc.vars}, Groups: map[string]Group{}})
			s := skipOf(res, "h")
			if s.Kind != SkipFailed || !strings.Contains(s.Reason, tc.want) || strings.Contains(s.Reason, v) {
				t.Errorf("skip = %+v, want a reason with %q and no value", s, tc.want)
			}
		})
	}
}

func TestConvertEvaluationFailure(t *testing.T) {
	inv := evaluated(nil)
	inv.Failed["h"] = "Error rendering template: no vault secrets found"
	res := mustConvert(t, inv)
	s := skipOf(res, "h")
	if len(res.Hosts) != 0 || s.Kind != SkipFailed || s.Reason != "Ansible could not evaluate its variables: Error rendering template: no vault secrets found" {
		t.Errorf("hosts = %+v, skipped = %+v", res.Hosts, res.Skipped)
	}

	// A host that is plainly not SSH is not a failure, whatever Ansible said.
	inv = evaluated(nil)
	inv.Hosts["h"] = map[string]any{"ansible_connection": "winrm"}
	inv.Failed["h"] = "the connection plugin was not found"
	if s := skipOf(mustConvert(t, inv), "h"); s.Kind != SkipNotSSH {
		t.Errorf("skipped = %+v", s)
	}

	// A connection that Ansible computed as not SSH.
	inv = evaluated(map[string]any{"ansible_connection": "local"})
	inv.Hosts["h"] = map[string]any{"ansible_connection": "{{ conn }}"}
	if s := skipOf(mustConvert(t, inv), "h"); s.Kind != SkipNotSSH || s.Reason != "ansible_connection is local, not SSH" {
		t.Errorf("skipped = %+v", s)
	}
}

func TestConvertSkipReasonsDoNotEchoValues(t *testing.T) {
	const v = "hunter2-do-not-leak"
	inv := &Inventory{Hosts: map[string]map[string]any{
		"a": {"ansible_user": "{{ " + v + " }}"},
		"b": {"ansible_ssh_common_args": "-o 'ProxyCommand=" + v},
		"c": {"ansible_connection": v + v + v + v},
		"d": {"ansible_ssh_common_args": "-o ProxyCommand=\"sshpass -p " + v + " ssh gw\""},
		"e": {"ansible_port": v},
		"f": {"ansible_ssh_private_key_file": "~" + v + "/k"},
		"g": {"ansible_become_method": v + v + v + v},
		"h": {"ansible_ssh_common_args": "-J -" + v},
	}}
	res := mustConvert(t, inv)
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), v) {
		t.Errorf("a value reached the result: %s", b)
	}
	// d keeps going without its command, g without its method.
	if len(res.Skipped) != 6 || hostByName(res, "g") == nil || hostByName(res, "d") == nil {
		t.Errorf("skipped = %+v", res.Skipped)
	}
}

func TestSecretVariablesAreNamedNotRead(t *testing.T) {
	vars := map[string]any{}
	for _, n := range secretVars {
		vars[n] = "dummy-" + n
	}
	res := mustConvert(t, &Inventory{Hosts: map[string]map[string]any{"h": vars}, Groups: map[string]Group{}})
	if len(res.Warnings) != len(secretVars) {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	b, _ := json.Marshal(res)
	if strings.Contains(string(b), "dummy-") {
		t.Errorf("a value reached the result: %s", b)
	}
}

func TestEvaluationNeverAsksForAPasswordVariable(t *testing.T) {
	args := strings.Join(evalArgs(Query{}), " ")
	for _, v := range secretVars {
		if strings.Contains(args, "'"+v+"'") || strings.Contains(args, v+" ") {
			t.Errorf("the evaluation asks for %s", v)
		}
	}
}

func TestSystemUserDatabaseIsTheDefaultForTildeUser(t *testing.T) {
	path, _, reason := resolveKeyPath("~root/k", Options{})
	if reason != "" && !strings.Contains(reason, "does not exist") {
		t.Fatalf("reason = %q", reason)
	}
	if reason == "" && !strings.HasSuffix(path, "/k") {
		t.Errorf("path = %q", path)
	}
	if _, _, reason := resolveKeyPath("~no-such-user-lemano/k", Options{}); !strings.Contains(reason, "does not exist") {
		t.Errorf("reason = %q", reason)
	}
}

// ssh option names holding a secret word name a setting and are not
// taken for a credential; values, and every other place, still are.
func TestLooksLikeSecretCommand(t *testing.T) {
	cases := []struct {
		cmd  string
		want bool
	}{
		{"ssh -o PasswordAuthentication=no -W %h:%p bastion", false},
		{"ssh -o passwordauthentication no -W %h:%p bastion", false},
		{"ssh -oNumberOfPasswordPrompts=0 -W %h:%p bastion", false},
		{"ssh -o 'PasswordAuthentication=no' -W %h:%p bastion", false},
		{"ssh -o NumberOfPasswordPrompts = 1 -W %h:%p bastion", false},
		{"nc -X 5 -x px:1080 %h %p", false},
		{"sshpass -p x ssh -W %h:%p gw", true},
		{"connect --password=x %h %p", true},
		{"ssh -o SomeOption=token123 -W %h:%p gw", true},
		{"ssh -o PasswordAuthentication=hunter-password -W %h:%p gw", true},
		{"ssh -o PasswordAuthenticationX=no -W %h:%p gw", true},
		{"ssh -o Password=x -W %h:%p gw", true},
		{"ssh -W %h:%p -i /keys/secret gw", true},
		{"curl -u ci:hunter2xyz https://px/%h", true},
		{"PROXY_KEY=abcdef123456 connect %h %p", true},
		{"ssh -p 2222 -W %h:%p gw", false},
	}
	for _, tc := range cases {
		if got := looksLikeSecretCommand(tc.cmd); got != tc.want {
			t.Errorf("looksLikeSecretCommand(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

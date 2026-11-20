// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func richOutput(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(fixturePath(t, "rich/evaluate.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func richInventory(t *testing.T) *Inventory {
	t.Helper()
	f, err := os.Open(fixturePath(t, "rich/list.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }() // read-only
	inv, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

// evaluatedFixture is the inventory and the evaluation that real Ansible
// printed for testdata/<dir>.
func evaluatedFixture(t *testing.T, dir string) *Inventory {
	t.Helper()
	f, err := os.Open(fixturePath(t, dir+"/list.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }() // read-only
	inv, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(fixturePath(t, dir+"/evaluate.txt"))
	if err != nil {
		t.Fatal(err)
	}
	inv.Values, inv.Failed = parseAdHoc(out)
	inv.Evaluated = true
	return inv
}

func TestParseAdHocRealOutput(t *testing.T) {
	values, failed := parseAdHoc(richOutput(t))

	if len(values) != 17 || len(failed) != 2 {
		t.Errorf("%d hosts evaluated and %d failed, want 17 and 2", len(values), len(failed))
	}
	v := values["t-02"]
	if v["ansible_host"] != "192.0.2.5" || v["ansible_user"] != "ops" || v["ansible_ssh_common_args"] != "-J ops@jump.example.invalid:2200" {
		t.Errorf("t-02 = %v", v)
	}
	if values["t-01"]["ansible_port"] != json.Number("2022") {
		t.Errorf("t-01 port = %#v", values["t-01"]["ansible_port"])
	}
	if values["b-02"]["ansible_become"] != false || values["b-01"]["ansible_become_method"] != "su" {
		t.Errorf("b-01 = %v, b-02 = %v", values["b-01"], values["b-02"])
	}
	if values["v-01"]["ansible_port"] != nil {
		t.Errorf("an unset variable is %#v", values["v-01"]["ansible_port"])
	}
	// A name with a space is read from the host's own answer, not from the line.
	if _, ok := values["My Host"]; !ok {
		t.Errorf("hosts = %v", keysOf(values))
	}
	for host, msg := range failed {
		if strings.ContainsAny(msg, "\r\n") || msg == "" {
			t.Errorf("%s: message %q", host, msg)
		}
	}
	if !strings.Contains(failed["x-01"], "'undefined_thing' is undefined") || strings.HasPrefix(failed["x-01"], "Task failed") {
		t.Errorf("x-01: %q", failed["x-01"])
	}
}

func keysOf[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestParseAdHocOddInput(t *testing.T) {
	values, failed := parseAdHoc([]byte(strings.Join([]string{
		"noise before",
		"a | SUCCESS => {",
		`    "msg": "{\"inventory_hostname\": \"a\", \"ansible_user\": \"u\"}"`,
		"}",
		"b | SUCCESS => {",
		`    "msg": "not json"`,
		"}",
		"c | FAILED! => {",
		`    "changed": false,`,
		`    "msg": "Task failed: first line\nsecond line with \u0007 a bell"`,
		"}",
		"d | UNREACHABLE! => {",
		`    "msg": 12`,
		"}",
		"e | FAILED! => {",
		`    "msg": broken`,
		"}",
		"f | CHANGED => {",
		`    "msg": "{\"ansible_user\": \"no host name in it\"}"`,
		"}",
		"g | FAILED! => {",
		`    "msg": "` + strings.Repeat("x", 500) + `"`,
		"}",
	}, "\n")))
	if values["a"]["ansible_user"] != "u" || len(values) != 2 {
		t.Errorf("values = %v", values)
	}
	if values["f"]["ansible_user"] != "no host name in it" {
		t.Errorf("a result without inventory_hostname is not attributed to the host of its line: %v", values)
	}
	for host, want := range map[string]string{
		"b": "Ansible's result for it could not be read",
		"c": "first line",
		"d": "Ansible gave no reason",
		"e": "Ansible's result for it could not be read",
	} {
		if failed[host] != want {
			t.Errorf("failed[%s] = %q, want %q", host, failed[host], want)
		}
	}
	if got := failed["g"]; !strings.HasSuffix(got, "...") || len([]rune(got)) != maxFailureText+3 {
		t.Errorf("a long message is not bounded: %d runes", len([]rune(got)))
	}
}

func TestEvaluateFillsEveryHost(t *testing.T) {
	// The fake prints the result of only some of the hosts: the others did
	// not get an answer, which is a failure to report, not a host to drop.
	dir := fakeAnsible(t, "cat "+fixturePath(t, "rich/list.json"))
	fakeAdHoc(t, dir, `printf '%s\n' 'v-01 | SUCCESS => {' '    "msg": "{\"inventory_hostname\": \"v-01\", \"ansible_user\": \"u\"}"' '}'; exit 2`)
	inv := richInventory(t)
	if err := Evaluate(context.Background(), Query{}, inv); err != nil {
		t.Fatal(err)
	}
	if !inv.Evaluated || inv.Values["v-01"]["ansible_user"] != "u" {
		t.Errorf("values = %v", inv.Values)
	}
	if inv.Failed["v-02"] != "Ansible printed no result for it" || len(inv.Failed) != 18 {
		t.Errorf("failed = %v", inv.Failed)
	}
}

func TestEvaluateErrors(t *testing.T) {
	const secret = "hunter2-do-not-leak"
	inv := func() *Inventory { return &Inventory{Hosts: map[string]map[string]any{"a": {}}} }

	t.Run("no result and an error", func(t *testing.T) {
		dir := fakeAnsible(t, "true")
		fakeAdHoc(t, dir, `echo "ERROR: ansible_password=`+secret+`" >&2; exit 1`)
		err := Evaluate(context.Background(), Query{Inventories: []string{"x"}}, inv())
		if err == nil || !strings.Contains(err.Error(), "exit status 1") || strings.Contains(err.Error(), secret) {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("ansible missing", func(t *testing.T) {
		// Hide any Ansible installed on the test machine.
		t.Setenv("PATH", fakeAnsible(t, "true"))
		err := Evaluate(context.Background(), Query{}, inv())
		if err == nil || !strings.Contains(err.Error(), "ansible was not found") {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("no host at all needs no answer", func(t *testing.T) {
		dir := fakeAnsible(t, "true")
		fakeAdHoc(t, dir, "exit 0")
		if err := Evaluate(context.Background(), Query{}, &Inventory{Hosts: map[string]map[string]any{}}); err != nil {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		old := evaluateTimeout
		evaluateTimeout = 300 * time.Millisecond
		t.Cleanup(func() { evaluateTimeout = old })
		dir := fakeAnsible(t, "true")
		fakeAdHoc(t, dir, "sleep 30")
		start := time.Now()
		err := Evaluate(context.Background(), Query{}, inv())
		if err == nil || !strings.Contains(err.Error(), "did not finish") || time.Since(start) > 4*time.Second {
			t.Errorf("error = %v after %s", err, time.Since(start))
		}
	})
}

func TestEvalArgsAskForConnectionVariablesOnly(t *testing.T) {
	args := evalArgs(Query{Inventories: []string{"a", "b"}, Limit: "web"})
	want := []string{"all", "--inventory=a", "--inventory=b", "--limit=web", "--module-name=debug"}
	for i, w := range want {
		if args[i] != w {
			t.Fatalf("args[%d] = %q, want %q", i, args[i], w)
		}
	}
	var module struct{ Msg string }
	if err := json.Unmarshal([]byte(strings.TrimPrefix(args[len(args)-1], "--args=")), &module); err != nil {
		t.Fatalf("the module arguments are not JSON: %v", err)
	}
	if !strings.HasPrefix(module.Msg, "{{ {") || !strings.HasSuffix(module.Msg, "} | to_json }}") {
		t.Errorf("msg = %s", module.Msg)
	}
	// The settings Ansible applies from its configuration are asked of its
	// own config lookup, for the ssh connection plugin; no file is read here.
	for _, option := range []string{"remote_user", "private_key_file", "ssh_common_args", "ssh_extra_args", "port", "timeout"} {
		want := "'config_" + option + "': lookup('ansible.builtin.config', '" + option + "', plugin_type='connection', plugin_name='ssh'"
		if !strings.Contains(module.Msg, want) {
			t.Errorf("the expression lacks %s", want)
		}
	}
	if !strings.Contains(module.Msg, "'ansible_ssh_timeout': ansible_ssh_timeout | default(none)") {
		t.Errorf("the expression lacks the connect timeout variable: %s", module.Msg)
	}
	if bytes.Contains([]byte(module.Msg), []byte("password")) || strings.Contains(module.Msg, "pass") {
		t.Errorf("the expression mentions a password variable: %s", module.Msg)
	}
}

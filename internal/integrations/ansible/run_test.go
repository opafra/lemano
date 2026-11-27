// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeAnsible puts a script named ansible-inventory first on PATH and
// returns the directory it is in. The script is sh.
func fakeAnsible(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	writeScript(t, filepath.Join(dir, Command), script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

// fakeAdHoc adds a script named ansible to the directory of fakeAnsible.
func fakeAdHoc(t *testing.T, dir, script string) {
	t.Helper()
	writeScript(t, filepath.Join(dir, AdHoc), script)
}

func writeScript(t *testing.T, path, script string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil { //nolint:gosec // G306: a test script that must be executable
		t.Fatal(err)
	}
}

// fakeRich installs both commands, answering with what ansible-core 2.21.5
// printed for testdata/rich: the inventory, and the evaluation of its hosts.
func fakeRich(t *testing.T) string {
	t.Helper()
	dir := fakeAnsible(t, "cat "+fixturePath(t, "rich/list.json"))
	fakeAdHoc(t, dir, "cat "+fixturePath(t, "rich/evaluate.txt"))
	return dir
}

func fixturePath(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRun(t *testing.T) {
	dir := fakeAnsible(t, `
printf '%s\n' "$@" > "$0.args"
printf '%s|%s' "$LEMANO_TEST_ENV" "$ANSIBLE_LOG_PATH" > "$0.env"
if read -r line; then echo "stdin was not closed" >&2; exit 9; fi
cat `+fixturePath(t, "rich/list.json")+`
`)
	fakeAdHoc(t, dir, `
printf '%s\n' "$@" > "$0.args"
printf '%s|%s|%s|%s' "$LEMANO_TEST_ENV" "$ANSIBLE_STDOUT_CALLBACK" "$ANSIBLE_LOG_PATH" "$ANSIBLE_NOCOLOR" > "$0.env"
printf '%s|%s|%s' "$ANSIBLE_LOAD_CALLBACK_PLUGINS" "$ANSIBLE_CALLBACKS_ENABLED" "$ANSIBLE_CALLBACK_WHITELIST" > "$0.callbacks"
ls "$ANSIBLE_CALLBACK_PLUGINS" > "$0.plugins"
if read -r line; then echo "stdin was not closed" >&2; exit 9; fi
cat `+fixturePath(t, "rich/evaluate.txt")+`
exit 2
`)
	t.Setenv("LEMANO_TEST_ENV", "visible")

	inv, err := Run(context.Background(), Query{Inventories: []string{"hosts.ini", "-odd path"}, Limit: "web:!db"})
	if err != nil {
		t.Fatal(err)
	}
	if len(inv.Hosts) != 19 || !inv.Evaluated {
		t.Errorf("hosts = %d, evaluated = %v", len(inv.Hosts), inv.Evaluated)
	}
	// What Ansible computed, templates rendered and vault decrypted, and what
	// it could not.
	if got := inv.Values["v-01"]["ansible_user"]; got != "vaulted-user" {
		t.Errorf("a vaulted ansible_user = %v", got)
	}
	if got := inv.Values["t-01"]["ansible_host"]; got != "t-01.example.invalid" {
		t.Errorf("a templated ansible_host = %v", got)
	}
	if got := inv.Values["t-01"]["ansible_port"]; got != json.Number("2022") {
		t.Errorf("a templated ansible_port = %#v", got)
	}
	if got := inv.Values["b-01"]["ansible_become"]; got != false {
		t.Errorf("ansible_become = %#v", got)
	}
	if msg := inv.Failed["x-01"]; !strings.Contains(msg, "'undefined_thing' is undefined") || strings.Contains(msg, "\n") {
		t.Errorf("failure of x-01 = %q", msg)
	}
	if msg := inv.Failed["d-01"]; !strings.Contains(msg, "connection plugin 'community.docker.docker' was not found") {
		t.Errorf("failure of d-01 = %q", msg)
	}
	if _, ok := inv.Values["x-01"]; ok {
		t.Error("a failed host has values")
	}

	args, err := os.ReadFile(filepath.Join(dir, Command+".args")) //nolint:gosec // G304: a test reads the files it wrote
	if err != nil {
		t.Fatal(err)
	}
	if want := "--list\n--inventory=hosts.ini\n--inventory=-odd path\n--limit=web:!db\n"; string(args) != want {
		t.Errorf("arguments:\n%s\nwant:\n%s", args, want)
	}
	adhoc, err := os.ReadFile(filepath.Join(dir, AdHoc+".args")) //nolint:gosec // G304: a test reads the files it wrote
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(adhoc), "\n"), "\n")
	if len(lines) < 6 || lines[0] != "all" || lines[1] != "--inventory=hosts.ini" || lines[2] != "--inventory=-odd path" ||
		lines[3] != "--limit=web:!db" || lines[4] != "--module-name=debug" || !strings.HasPrefix(lines[5], "--args={") {
		t.Errorf("arguments of the evaluation:\n%s", adhoc)
	}
	// The expression asks for the connection variables and nothing else: no
	// password variable is ever evaluated.
	for _, v := range evalVars {
		if !strings.Contains(string(adhoc), "'"+v+"'") {
			t.Errorf("the evaluation does not ask for %s", v)
		}
	}
	if env, _ := os.ReadFile(filepath.Join(dir, Command+".env")); string(env) != "visible|/dev/null" { //nolint:gosec // G304: a test reads the files it wrote
		t.Errorf("%s did not get the caller's environment, with no log file: %q", Command, env)
	}
	if env, _ := os.ReadFile(filepath.Join(dir, AdHoc+".env")); string(env) != "visible|lemano_eval|/dev/null|1" { //nolint:gosec // G304: a test reads the files it wrote
		t.Errorf("environment of the evaluation = %q", env)
	}
	// Nothing but the screen output may see the evaluated values: the only
	// callback enabled is the minimal one, and the only folder callbacks are
	// searched for in holds the evaluation's own screen output, whatever
	// ansible.cfg says.
	if cb, _ := os.ReadFile(filepath.Join(dir, AdHoc+".callbacks")); string(cb) != "true|ansible.builtin.minimal|ansible.builtin.minimal" { //nolint:gosec // G304: a test reads the files it wrote
		t.Errorf("callback settings of the evaluation = %q", cb)
	}
	if pl, _ := os.ReadFile(filepath.Join(dir, AdHoc+".plugins")); string(pl) != "lemano_eval.py\n" { //nolint:gosec // G304: a test reads the files it wrote
		t.Errorf("callback folder of the evaluation holds %q", pl)
	}
}

func TestRunWithoutInventoryOrLimit(t *testing.T) {
	dir := fakeAnsible(t, `printf '%s\n' "$@" > "$0.args"; cat `+fixturePath(t, "rich/list.json"))
	fakeAdHoc(t, dir, `printf '%s\n' "$@" > "$0.args"; cat `+fixturePath(t, "rich/evaluate.txt"))
	if _, err := Run(context.Background(), Query{}); err != nil {
		t.Fatal(err)
	}
	if args, _ := os.ReadFile(filepath.Join(dir, Command+".args")); string(args) != "--list\n" { //nolint:gosec // G304: a test reads the files it wrote
		t.Errorf("arguments = %q", args)
	}
	if args, _ := os.ReadFile(filepath.Join(dir, AdHoc+".args")); !strings.HasPrefix(string(args), "all\n--module-name=debug\n") { //nolint:gosec // G304: a test reads the files it wrote
		t.Errorf("arguments of the evaluation = %q", args)
	}
}

func TestRunFailureShowsStatusNotErrorOutput(t *testing.T) {
	fakeAnsible(t, `echo "ERROR: bad line: ansible_password=hunter2-do-not-leak" >&2; exit 3`)
	_, err := Run(context.Background(), Query{Inventories: []string{"hosts.ini"}})
	if err == nil {
		t.Fatal("a failing command succeeded")
	}
	msg := err.Error()
	if !strings.Contains(msg, "status 3") || !strings.Contains(msg, "ansible-inventory --list --inventory=hosts.ini") {
		t.Errorf("error lacks the status or the command to run by hand: %v", err)
	}
	if strings.Contains(msg, "hunter2") || strings.Contains(msg, "bad line") {
		t.Errorf("error shows the command's error output: %v", err)
	}
}

func TestRunBadOutputDoesNotEchoIt(t *testing.T) {
	fakeAnsible(t, `echo '{"ansible_password": "hunter2-do-not-leak" oops'`)
	_, err := Run(context.Background(), Query{})
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("error = %v", err)
	}
}

func TestRunNotFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := Run(context.Background(), Query{})
	if err == nil || !strings.Contains(err.Error(), "--from-json") {
		t.Errorf("error = %v, want one that points to --from-json", err)
	}
}

func TestRunTimeoutStopsTheWholeProcessGroup(t *testing.T) {
	old := runTimeout
	runTimeout = 300 * time.Millisecond
	t.Cleanup(func() { runTimeout = old })
	marker := filepath.Join(t.TempDir(), "survived")
	// A dynamic inventory is a script that starts other programs; the
	// grandchild keeps the output pipe open and would write the marker
	// after the timeout if it were not killed.
	fakeAnsible(t, `(sleep 2; echo alive > `+marker+`) & sleep 30`)

	start := time.Now()
	_, err := Run(context.Background(), Query{})
	if err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("error = %v", err)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("Run took %s after a 300ms timeout", took)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Error("a process the command started outlived the timeout")
	}
}

func TestRunInterrupted(t *testing.T) {
	fakeAnsible(t, `sleep 30`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	_, err := Run(ctx, Query{})
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("error = %v", err)
	}
}

func TestCappedBuffer(t *testing.T) {
	c := cappedBuffer{limit: 10}
	if n, err := c.Write([]byte("0123456789")); n != 10 || err != nil || c.over {
		t.Fatalf("at the limit: n=%d err=%v over=%v", n, err, c.over)
	}
	if n, err := c.Write([]byte("abcdef")); n != 6 || err != nil || !c.over {
		t.Fatalf("over the limit: n=%d err=%v over=%v", n, err, c.over)
	}
	if c.buf.Len() != 11 {
		t.Errorf("kept %d bytes, want limit+1", c.buf.Len())
	}
}

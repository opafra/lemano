// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

// fakePasswordAnsible puts a script named ansible first on PATH and returns
// the directory it is in.
func fakePasswordAnsible(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	writeScript(t, filepath.Join(dir, AdHoc), script)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// answer is what the minimal screen output prints for one host: the login
// and the sudo password, in base64 or "-".
func answer(host, login, sudo string) string {
	return host + ` | SUCCESS => {\n    "msg": "lemano-password:` + login + `:` + sudo + `"\n}\n`
}

func passwordRequest(host string, purpose connector.PasswordPurpose, inventories ...string) connector.PasswordRequest {
	return connector.PasswordRequest{
		Ref:     connector.SecretRef{Kind: connector.SecretAnsible, Value: host, Inventories: inventories},
		Purpose: purpose, Target: "web", User: "lemano", Address: "192.0.2.1:22",
	}
}

func TestPasswordAsksAnsibleForOneHost(t *testing.T) {
	const pw = "p@ss w0rd/é\"\\{{x}}" //nolint:gosec // G101: a made-up password for the test
	dir := fakePasswordAnsible(t, `
printf '%s\n' "$@" > "$0.args"
printf '%s|%s|%s|%s|%s|%s|%s' "$ANSIBLE_STDOUT_CALLBACK" "$ANSIBLE_LOG_PATH" "$ANSIBLE_LOAD_CALLBACK_PLUGINS" \
  "$ANSIBLE_CALLBACKS_ENABLED" "$ANSIBLE_CALLBACK_WHITELIST" "$ANSIBLE_CALLBACK_PLUGINS" "$LEMANO_TEST_ENV" > "$0.env"
if read -r line; then echo "stdin was not closed" >&2; exit 9; fi
printf '`+answer("web-01.example", b64("other"), "-")+answer("Web_01.eu", b64(pw), "-")+`'
`)
	t.Setenv("LEMANO_TEST_ENV", "visible")

	s, err := Password(t.Context(), passwordRequest("Web_01.eu", connector.PurposeLogin, "inv/hosts.yml", "web,db,"))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(s.Bytes()); got != pw {
		t.Errorf("password = %q, want %q", got, pw)
	}

	args, err := os.ReadFile(filepath.Join(dir, AdHoc+".args")) //nolint:gosec // G304: a test reads the files it wrote
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(args), "\n"), "\n")
	if len(lines) != 6 || lines[0] != "all" || lines[1] != "--inventory=inv/hosts.yml" || lines[2] != "--inventory=web,db," ||
		lines[3] != `--limit=~^Web_01\.eu$` || lines[4] != "--module-name=debug" || !strings.HasPrefix(lines[5], "--args={") {
		t.Errorf("arguments:\n%s", args)
	}
	// A login password asks for the login variables only, and holds no
	// password in the expression.
	for _, v := range loginPasswordVars {
		if !strings.Contains(lines[5], v) {
			t.Errorf("the expression does not read %s: %s", v, lines[5])
		}
	}
	for _, v := range sudoPasswordVars {
		if strings.Contains(lines[5], v) {
			t.Errorf("a login password asks for %s: %s", v, lines[5])
		}
	}
	env, err := os.ReadFile(filepath.Join(dir, AdHoc+".env")) //nolint:gosec // G304: a test reads the files it wrote
	if err != nil {
		t.Fatal(err)
	}
	if want := "minimal|/dev/null|false|ansible.builtin.minimal|ansible.builtin.minimal|/dev/null|visible"; string(env) != want {
		t.Errorf("environment = %q, want %q", env, want)
	}
}

// TestPasswordVariablesAreReadInAnsiblesOrder checks the expression: the
// variables are assigned from the least preferred to the most preferred, so
// that the most preferred one that is set is the last assignment and wins,
// as it does for Ansible (observed with each variable holding another value).
func TestPasswordVariablesAreReadInAnsiblesOrder(t *testing.T) {
	for _, tc := range []struct {
		login, sudo bool
		wantOrder   []string
	}{
		{true, false, []string{"ansible_password", "ansible_ssh_pass", "ansible_ssh_password"}},
		{false, true, []string{"ansible_become_password", "ansible_become_pass", "ansible_sudo_pass"}},
	} {
		args := passwordArgs(connector.SecretRef{Kind: connector.SecretAnsible, Value: "h"}, tc.login, tc.sudo)
		expr := args[len(args)-1]
		last := -1
		for _, v := range tc.wantOrder {
			i := strings.Index(expr, v+" | default")
			if i <= last {
				t.Errorf("%s is not read after the less preferred ones in %s", v, expr)
			}
			last = i
		}
		if !tc.login && !strings.Contains(expr, `lemano-password:\" ~ \"-\"`) {
			t.Errorf("a sudo password request leaves the login field open: %s", expr)
		}
	}
}

func TestPasswordsOfOneHostComeFromOneRun(t *testing.T) {
	dir := fakePasswordAnsible(t, `
echo run >> "$0.runs"
printf '%s' "$ANSIBLE_CONFIG" > "$0.config"
pwd > "$0.pwd"
printf '`+answer("web", b64("login-pw"), b64("sudo-pw"))+`'
`)
	cfgDir := t.TempDir()
	cfg := filepath.Join(cfgDir, "ansible.cfg")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	login, sudo := passwordRequest("web", connector.PurposeLogin, "inv"), passwordRequest("web", connector.PurposeSudo, "inv")
	login.Ref.Config, sudo.Ref.Config = cfg, cfg

	res := Passwords(t.Context(), []connector.PasswordRequest{login, sudo})
	if len(res) != 2 || res[0].Err != nil || res[1].Err != nil ||
		string(res[0].Secret.Bytes()) != "login-pw" || string(res[1].Secret.Bytes()) != "sudo-pw" {
		t.Fatalf("results = %+v", res)
	}
	runs, _ := os.ReadFile(filepath.Join(dir, AdHoc+".runs")) //nolint:gosec // G304: a test reads the files it wrote
	if string(runs) != "run\n" {
		t.Errorf("Ansible ran %d times for two passwords", strings.Count(string(runs), "run"))
	}
	// The configuration is passed explicitly, and Ansible runs in its folder.
	if got, _ := os.ReadFile(filepath.Join(dir, AdHoc+".config")); string(got) != cfg { //nolint:gosec // G304: a test reads the files it wrote
		t.Errorf("ANSIBLE_CONFIG = %q, want %q", got, cfg)
	}
	got, _ := os.ReadFile(filepath.Join(dir, AdHoc+".pwd")) //nolint:gosec // G304: a test reads the files it wrote
	if want, _ := filepath.EvalSymlinks(cfgDir); strings.TrimSpace(string(got)) != want && strings.TrimSpace(string(got)) != cfgDir {
		t.Errorf("Ansible ran in %q, want the configuration's folder %q", strings.TrimSpace(string(got)), cfgDir)
	}

	// Both variables are named in their own errors when one is unset.
	fakePasswordAnsible(t, `printf '`+answer("web", b64("login-pw"), "-")+`'`)
	res = Passwords(t.Context(), []connector.PasswordRequest{login, sudo})
	if res[0].Err != nil || string(res[0].Secret.Bytes()) != "login-pw" || res[1].Err == nil ||
		!strings.Contains(res[1].Err.Error(), "ansible_become_password") || strings.Contains(res[1].Err.Error(), "ansible_password") {
		t.Errorf("results = %+v", res)
	}
}

func TestPasswordsWithoutAConfigurationKeepTheCallersEnvironment(t *testing.T) {
	dir := fakePasswordAnsible(t, `
printf '%s|%s' "${ANSIBLE_CONFIG-unset}" "$(pwd)" > "$0.seen"
printf '`+answer("web", b64("x"), "-")+`'
`)
	t.Setenv("ANSIBLE_CONFIG", "/the/callers/ansible.cfg")
	cwd, _ := os.Getwd()
	if _, err := Password(t.Context(), passwordRequest("web", connector.PurposeLogin)); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, AdHoc+".seen")) //nolint:gosec // G304: a test reads the files it wrote
	if want := "/the/callers/ansible.cfg|" + cwd; string(got) != want {
		t.Errorf("saw %q, want %q", got, want)
	}
}

func TestPasswordWithAMissingConfigurationFile(t *testing.T) {
	fakePasswordAnsible(t, `echo "the fake ran" >&2; exit 9`)
	req := passwordRequest("web", connector.PurposeLogin)
	req.Ref.Config = filepath.Join(t.TempDir(), "gone.cfg")
	_, err := Password(t.Context(), req)
	if err == nil || !strings.Contains(err.Error(), "configuration file") || !strings.Contains(err.Error(), "host web") {
		t.Errorf("error = %v", err)
	}
}

func TestPasswordSudoVariables(t *testing.T) {
	dir := fakePasswordAnsible(t, `
printf '%s\n' "$@" > "$0.args"
printf '`+answer("web", "-", b64("sudo-pw"))+`'
`)
	s, err := Password(t.Context(), passwordRequest("web", connector.PurposeSudo))
	if err != nil || string(s.Bytes()) != "sudo-pw" {
		t.Fatalf("Password = %v, %v", s, err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, AdHoc+".args")) //nolint:gosec // G304: a test reads the files it wrote
	text := string(args)
	if !strings.Contains(text, "ansible_become_password") || !strings.Contains(text, "ansible_become_pass") || !strings.Contains(text, "ansible_sudo_pass") ||
		strings.Contains(text, "ansible_password") || strings.Contains(text, "--inventory") {
		t.Errorf("arguments:\n%s", text)
	}
}

func TestPasswordFailures(t *testing.T) {
	const leaked = "LEAKED-WORD"
	for _, tc := range []struct {
		name, script, want string
	}{
		{"none set", `printf '` + answer("web", "-", "-") + `'`, "sets none of these variables"},
		{"no result for the host", `printf '` + answer("other", b64("x"), "-") + `'; exit 2`, "gave no answer (exit status 2)"},
		{"no vault password", `echo 'Attempting to decrypt but no vault secrets found. ` + leaked + `' >&2; exit 2`, "has no vault password"},
		{"no vault password on stdout", `printf 'web | FAILED! => {\n "msg": "no vault secrets found ` + leaked + `"\n}\n'; exit 2`, "has no vault password"},
		{"vault password file", `echo "[ERROR]: The vault password file /home/op/.vault ` + leaked + ` was not found" >&2; exit 1`, "cannot use the vault password file"},
		{"wrong vault password", `echo 'Decryption failed (no vault secrets were found that could decrypt) ` + leaked + `' >&2; exit 2`, "does not decrypt it"},
		{"undefined", `echo "'nosuchvar' is undefined ` + leaked + `" >&2; exit 2`, "does not define"},
		{"no such host", `echo 'leaves us with no hosts to target ` + leaked + `' >&2; exit 1`, "finds no such host"},
		{"multi-line", `printf '` + answer("web", b64("line1\nline2"), "-") + `'`, "not a single line"},
		{"unreadable", `printf 'web | SUCCESS => {\n "msg": "lemano-password:!!!"\n}\n'`, "gave no answer"},
		{"not base64", `printf '` + answer("web", "a", "-") + `'`, "could not be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePasswordAnsible(t, tc.script)
			s, err := Password(t.Context(), passwordRequest("web", connector.PurposeLogin))
			if err == nil {
				t.Fatalf("Password = %v, want an error", s)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to contain %q", err, tc.want)
			}
			// It names the host and the variables, and holds nothing Ansible printed.
			for _, want := range []string{"host web", strings.Join(loginPasswordVars, ", ")} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to name %q", err, want)
				}
			}
			if strings.Contains(err.Error(), leaked) {
				t.Errorf("error %q repeats what Ansible printed", err)
			}
		})
	}
}

func TestPasswordWithoutAnsible(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := Password(t.Context(), passwordRequest("web", connector.PurposeSudo))
	if err == nil || !strings.Contains(err.Error(), "ansible was not found on PATH") ||
		!strings.Contains(err.Error(), "host web") || !strings.Contains(err.Error(), "ansible_become_password") {
		t.Errorf("error = %v", err)
	}
}

func TestPasswordRefusesAPatternAsHost(t *testing.T) {
	fakePasswordAnsible(t, `echo "the host was not checked" >&2; exit 9`)
	for _, host := range []string{"a:b", "web*", "", "a,b", "~x"} {
		if _, err := Password(t.Context(), passwordRequest(host, connector.PurposeLogin)); err == nil || !strings.Contains(err.Error(), "not a host name") {
			t.Errorf("host %q: error = %v", host, err)
		}
	}
}

func TestPasswordTimeout(t *testing.T) {
	fakePasswordAnsible(t, `sleep 30`)
	old := passwordTimeout
	passwordTimeout = 200 * time.Millisecond
	t.Cleanup(func() { passwordTimeout = old })
	start := time.Now()
	_, err := Password(t.Context(), passwordRequest("web", connector.PurposeLogin))
	if err == nil || !strings.Contains(err.Error(), "did not answer in 200ms") {
		t.Errorf("error = %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
}

func TestPasswordInterrupted(t *testing.T) {
	fakePasswordAnsible(t, `sleep 30`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := Password(ctx, passwordRequest("web", connector.PurposeLogin))
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("error = %v", err)
	}
}

// TestPasswordHostPatternMatchesOnlyTheHost checks the regular expression
// that selects the host: the whole name, with its dots and plus signs as
// themselves.
func TestPasswordHostPatternMatchesOnlyTheHost(t *testing.T) {
	args := passwordArgs(connector.SecretRef{Kind: connector.SecretAnsible, Value: "a.b+c-d_e@f"}, true, false)
	if want := `--limit=~^a\.b\+c-d_e@f$`; !slices.Contains(args, want) {
		t.Errorf("arguments = %q, want %q among them", args, want)
	}
}

func TestConfigFile(t *testing.T) {
	for _, tc := range []struct{ name, script, want string }{
		{"a file", `printf 'ansible [core 2.21.5]\n  config file = /home/op/proj/ansible.cfg\n  configured module search path = x\n'`, "/home/op/proj/ansible.cfg"},
		{"none", `printf 'ansible [core 2.21.5]\n  config file = None\n'`, ""},
		{"a relative one is not trusted", `printf '  config file = ansible.cfg\n'`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePasswordAnsible(t, tc.script)
			got, err := ConfigFile(t.Context())
			if err != nil || got != filepath.FromSlash(tc.want) {
				t.Errorf("ConfigFile = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
	fakePasswordAnsible(t, `echo nothing useful`)
	if _, err := ConfigFile(t.Context()); err == nil {
		t.Error("an output that does not name the configuration file gave no error")
	}
	fakePasswordAnsible(t, `exit 3`)
	if _, err := ConfigFile(t.Context()); err == nil {
		t.Error("a failing ansible gave no error")
	}
}

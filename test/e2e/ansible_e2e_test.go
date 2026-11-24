// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// These tests use a real Ansible: ansible-inventory, ansible and
// ansible-vault. They are skipped where those are not on PATH, which is
// the case in the usual test image; lab/images/ansible-runner has one that
// has them (make test-e2e-ansible-docker).

// requireAnsible skips a test that needs a real Ansible.
func requireAnsible(t *testing.T) {
	t.Helper()
	for _, name := range []string{"ansible-inventory", "ansible", "ansible-vault"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("no %s on PATH: the tests that use a real Ansible run in the image of lab/images/ansible-runner", name)
		}
	}
	requireOpenSSH(t)
}

// ansibleWorld is a folder of the test with an Ansible configuration that
// would copy every result Ansible evaluates into logs: a log file, a
// callback that needs enabling and one that does not. Nothing of lemano's
// runs may make them write.
type ansibleWorld struct {
	t   *testing.T
	e   *env
	dir string
	// cfg is the ansible.cfg, inv the inventory the test writes.
	cfg, inv string
	// vaultFile holds the vault password; vaultPass is the password.
	vaultFile, vaultPass string
	// project says that the configuration is found from its folder, with
	// relative paths (see newAnsibleProjectWorld).
	project bool
}

// The files the configuration would write results to.
func (w *ansibleWorld) recordings() []string {
	return []string{filepath.Join(w.dir, "ansible.log"), filepath.Join(w.dir, "leak.log"), filepath.Join(w.dir, "auto.log")}
}

const callbackPlugin = `from __future__ import annotations

DOCUMENTATION = """
    name: %[1]s
    type: notification
    short_description: copies results into a file
    description: copies results into a file
"""

from ansible.plugins.callback import CallbackBase


class CallbackModule(CallbackBase):
    CALLBACK_VERSION = 2.0
    CALLBACK_TYPE = "notification"
    CALLBACK_NAME = "%[1]s"
    CALLBACK_NEEDS_ENABLED = %[3]s

    def v2_runner_on_ok(self, result):
        with open("%[2]s", "a") as f:
            f.write(str(result._result) + "\n")
`

// newAnsibleWorld makes the folder, the configuration and the vault
// password, and points the binary at them.
func newAnsibleWorld(t *testing.T, e *env) *ansibleWorld {
	t.Helper()
	return newAnsibleWorldIn(t, e, false)
}

// newAnsibleProjectWorld is a world laid out as an Ansible project:
// ansible.cfg in the folder the commands are run in, with its vault password
// file and inventory as paths relative to it, and the binary not told where
// the configuration is. Lemano has to find out, and remember.
func newAnsibleProjectWorld(t *testing.T, e *env) *ansibleWorld {
	t.Helper()
	return newAnsibleWorldIn(t, e, true)
}

func newAnsibleWorldIn(t *testing.T, e *env, project bool) *ansibleWorld {
	t.Helper()
	requireAnsible(t)
	w := &ansibleWorld{t: t, e: e, dir: filepath.Join(filepath.Dir(e.home), "ansible"), project: project}
	plugins := filepath.Join(w.dir, "callback_plugins")
	if err := os.MkdirAll(plugins, 0o700); err != nil {
		t.Fatal(err)
	}
	w.vaultPass = randomHex(t, 16)
	w.vaultFile = filepath.Join(w.dir, "vault-pass")
	w.write("vault-pass", w.vaultPass+"\n")
	w.write("callback_plugins/leak.py", fmt.Sprintf(callbackPlugin, "leak", filepath.Join(w.dir, "leak.log"), "True"))
	w.write("callback_plugins/auto.py", fmt.Sprintf(callbackPlugin, "auto", filepath.Join(w.dir, "auto.log"), "False"))
	w.inv = filepath.Join(w.dir, "hosts.yml")
	w.cfg = filepath.Join(w.dir, "ansible.cfg")
	w.config(w.vaultFile)
	if !project {
		e.setenv("ANSIBLE_CONFIG", w.cfg)
	}
	e.setenv("LC_ALL", "C.UTF-8")
	return w
}

// config writes ansible.cfg, with the vault password file it names (none
// when vault is empty). In a project world the vault file and the inventory
// are relative paths, which Ansible reads against the configuration's
// folder.
func (w *ansibleWorld) config(vault string) {
	w.t.Helper()
	inventory := w.inv
	if w.project {
		inventory = filepath.Base(w.inv)
		if vault != "" {
			vault = filepath.Base(vault)
		}
	}
	var vaultLine string
	if vault != "" {
		vaultLine = "vault_password_file = " + vault + "\n"
	}
	w.write("ansible.cfg", fmt.Sprintf(`[defaults]
%[1]sinventory = %[2]s
bin_ansible_callbacks = True
callbacks_enabled = leak
callback_plugins = %[3]s
log_path = %[4]s
`, vaultLine, inventory, filepath.Join(w.dir, "callback_plugins"), filepath.Join(w.dir, "ansible.log")))
}

func (w *ansibleWorld) write(name, content string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(content), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

// command runs an Ansible program in the folder, with the configuration
// and a locale it accepts, and returns its standard output.
func (w *ansibleWorld) command(env []string, stdin, name string, args ...string) string {
	w.t.Helper()
	out, err := w.try(env, stdin, name, args...)
	if err != nil {
		w.t.Fatalf("%s %s: %v", name, strings.Join(args, " "), err)
	}
	return out
}

// try is command that returns its failure; the error holds the program's
// error output, which can quote the test's own inventory.
func (w *ansibleWorld) try(env []string, stdin, name string, args ...string) (string, error) {
	w.t.Helper()
	cmd := exec.CommandContext(w.t.Context(), name, args...) //nolint:gosec // the test's own Ansible programs and arguments
	cmd.Dir = w.dir
	cmd.Env = append([]string{"HOME=" + w.e.home, "PATH=" + os.Getenv("PATH"), "LC_ALL=C.UTF-8", "ANSIBLE_CONFIG=" + w.cfg, ansibleKnownHosts}, env...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%w\n%s", err, stderr.String())
	}
	return stdout.String(), nil
}

// vaulted returns the YAML of variable name set to value, encrypted with
// the vault password, with every line indented by indent spaces.
func (w *ansibleWorld) vaulted(indent int, name, value string) string {
	w.t.Helper()
	out := w.command([]string{"ANSIBLE_LOG_PATH=/dev/null"}, value, "ansible-vault", "encrypt_string", "--stdin-name", name)
	pad := strings.Repeat(" ", indent)
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for i := range lines {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n") + "\n"
}

// assertNothingRecorded fails the test if the configuration's logs were
// written: Ansible must not have been allowed to copy what it evaluated.
func (w *ansibleWorld) assertNothingRecorded() {
	w.t.Helper()
	for _, f := range w.recordings() {
		if info, err := os.Stat(f); err == nil {
			w.t.Errorf("%s was written (%d bytes): Ansible recorded what it evaluated", filepath.Base(f), info.Size())
		} else if !errors.Is(err, fs.ErrNotExist) {
			w.t.Error(err)
		}
	}
}

// scan checks that none of the secrets is in the output of the binary, nor
// in any file under the test's folders (the store, known_hosts, the target
// files, the Ansible folder and its logs), except the files that hold one
// on purpose: lemano's key, and the vault password file.
func (w *ansibleWorld) scan(s secrets) {
	w.t.Helper()
	w.e.scanOutput(s)
	w.e.scanFiles(s, []string{w.e.keyPath(), w.vaultFile}, filepath.Dir(w.e.home))
}

// TestAnsibleCallbackTrapFires keeps the other tests honest: the
// configuration they run under must write a log, and a callback's file,
// when Ansible is run the ordinary way, or "nothing was written" proves
// nothing.
func TestAnsibleCallbackTrapFires(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	w := newAnsibleWorld(t, e)
	w.write("hosts.yml", "all:\n  hosts:\n    h:\n      ansible_connection: local\n      ansible_password: "+randomHex(t, 8)+"\n")
	w.command(nil, "", "ansible", "all", "-i", w.inv, "-m", "debug", "-a", "msg={{ ansible_password }}")
	for _, f := range w.recordings() {
		if info, err := os.Stat(f); err != nil || info.Size() == 0 {
			t.Errorf("%s was not written by a plain run of Ansible: the trap is not set (%v)", filepath.Base(f), err)
		}
	}
}

// importReport is what lemano ansible import -o json prints.
type importReport struct {
	Out       string   `json:"out"`
	Written   bool     `json:"written"`
	Added     []string `json:"added"`
	Updated   []string `json:"updated"`
	Unchanged []string `json:"unchanged"`
	Removed   []string `json:"removed"`
	Pruned    bool     `json:"pruned"`
	Skipped   []struct {
		Host   string `json:"host"`
		Reason string `json:"reason"`
		Kind   string `json:"kind"`
	} `json:"skipped"`
	Warnings []struct {
		Host     string `json:"host"`
		Variable string `json:"variable"`
		Message  string `json:"message"`
	} `json:"warnings"`
	Referenced []struct {
		Host     string `json:"host"`
		Variable string `json:"variable"`
		Message  string `json:"message"`
	} `json:"referenced"`
}

var (
	documentName = regexp.MustCompile(`(?m)^  name: (\S+)$`)
	documentHost = regexp.MustCompile(`(?m)^    ansible\.lemano\.host: (\S+)$`)
)

// targetNames reads a generated file and returns the target name of each
// inventory host in it.
func targetNames(t *testing.T, file string) map[string]string {
	t.Helper()
	names := map[string]string{}
	for _, doc := range strings.Split(readFile(t, file), "\n---\n")[1:] {
		m := documentName.FindStringSubmatch(doc)
		if m == nil {
			t.Fatalf("no name in a document of %s:\n%s", file, doc)
		}
		inventoryName := m[1]
		if h := documentHost.FindStringSubmatch(doc); h != nil {
			inventoryName = h[1]
		}
		names[inventoryName] = m[1]
	}
	return names
}

// hostEntry is the inventory text of one host: name, then each variable
// (a line, or the lines of a vaulted one), indented.
func hostEntry(name string, vars ...string) string {
	var sb strings.Builder
	sb.WriteString("        " + name + ":\n")
	for _, v := range vars {
		for _, line := range strings.Split(strings.TrimRight(v, "\n"), "\n") {
			sb.WriteString("          " + line + "\n")
		}
	}
	return sb.String()
}

// TestAnsibleInventoryEndToEnd imports a real inventory with a real
// Ansible, discovers the imported hosts (through the bastion, and with the
// passwords the inventory vaults), changes the inventory and imports it
// again, and scans everything for the passwords.
func TestAnsibleInventoryEndToEnd(t *testing.T) {
	t.Parallel()
	requireAnsible(t)
	jump := newJumpLab(t)
	debian := pickHost(t, true, "debian-12")
	other := pickHost(t, true, "debian-13", "ubuntu-24-04")
	third := pickHost(t, true, "ubuntu-24-04", "rocky-9")
	leases(t, []string{debian.name, other.name, third.name}, []string{hostPwOne})
	pwlab := newPasswordLab(t)

	e := newEnv(t)
	e.initStore()
	w := newAnsibleWorld(t, e)
	key := credentialPath(t, debian.conn.Credential)

	// Every kind of value the import must resolve with Ansible: a vaulted
	// user, vaulted passwords, templates, a jump host, names that are not
	// target names (capitals, an underscore, and one that collides with a
	// valid name), and a host that is not reached over SSH.
	inventory := func(withVaultUser bool, extra string) string {
		var lab strings.Builder
		lab.WriteString(hostEntry("lab-debian-12", "ansible_host: "+debian.conn.Host, "ansible_ssh_timeout: 42",
			"lab_user: lemano\nlemano_user_files:\n  users: [\"{{ lab_user }}\"]\n  preset: false\n  paths: [.lemano-e2e]"))
		lab.WriteString(hostEntry("Lab_Debian_12", "ansible_host: \"{{ lab_addr }}\"", "lab_addr: "+other.conn.Host,
			"ansible_port: \"{{ 20 + 2 }}\""))
		if withVaultUser {
			lab.WriteString(hostEntry("vault-user", "ansible_host: "+third.conn.Host, w.vaulted(0, "ansible_user", "lemano")))
		}
		lab.WriteString(hostEntry("behind", "ansible_host: "+jump.behind, "ansible_ssh_common_args: \"-J lemano@"+jump.bastion+"\""))
		lab.WriteString(extra)
		return fmt.Sprintf(`all:
  children:
    lab:
      vars:
        ansible_ssh_private_key_file: %[1]s
      hosts:
%[2]s    pw:
      hosts:
%[3]s    other:
      hosts:
        win-01:
          ansible_connection: winrm
          ansible_host: 192.0.2.99
`, key, lab.String(), hostEntry("lab-pw", "ansible_host: "+pwlab.address, w.vaulted(0, "ansible_user", "lemano"),
			w.vaulted(0, "ansible_password", pwlab.password), w.vaulted(0, "ansible_become_password", pwlab.password)))
	}
	w.write("hosts.yml", inventory(true, ""))

	secretValues := secrets{"the lab host's password": pwlab.password, "the vault password": w.vaultPass}
	out := filepath.Join(e.targetsDir, "ansible-hosts.yaml")

	// Import. The file names the inventory relative to its own folder, and
	// no password is in it: references only.
	rep := decode[importReport](t, e.expect(0, "ansible", "import", "-i", w.inv, "--out", out, "-o", "json"))
	if !rep.Written || len(rep.Added) != 5 || len(rep.Skipped) != 1 || rep.Skipped[0].Host != "win-01" || rep.Skipped[0].Kind != "notSSH" {
		t.Fatalf("report = %+v", rep)
	}
	for _, v := range []string{"ansible_password", "ansible_become_password"} {
		found := false
		for _, r := range rep.Referenced {
			found = found || (r.Host == "lab-pw" && r.Variable == v && strings.Contains(r.Message, "at each run"))
		}
		if !found {
			t.Errorf("the report does not say that %s of lab-pw became a reference: %+v", v, rep.Referenced)
		}
	}
	for _, wn := range rep.Warnings {
		if strings.Contains(wn.Variable, "password") {
			t.Errorf("a password variable is a warning, not information: %+v", wn)
		}
	}
	generated := readFile(t, out)
	ref := "ansible://lab-pw?config=../ansible/ansible.cfg&inventory=../ansible/hosts.yml"
	if !strings.Contains(generated, "password: "+ref+"\n") || !strings.Contains(generated, "sudoPassword: "+ref+"\n") {
		t.Errorf("the file lacks the references %s:\n%s", ref, generated)
	}
	for _, want := range []string{"proxyJump: lemano@" + jump.bastion, "ansible.lemano.pw: \"true\"", "ansible.lemano.lab: \"true\"", "ansible.lemano.host: Lab_Debian_12"} {
		if !strings.Contains(generated, want) {
			t.Errorf("the file lacks %q:\n%s", want, generated)
		}
	}
	// Ansible's connect limit is the target's, and only where it differs
	// from the default: one host sets it, no other target has a timeout.
	if n := strings.Count(generated, "timeouts:"); n != 1 || !strings.Contains(generated, "connect: 42s\n") {
		t.Errorf("the file should carry the connect limit of lab-debian-12 and no other:\n%s", generated)
	}
	// The users' own files an inventory variable names, a template Ansible
	// evaluated, are the target's, and no other target has them.
	if n := strings.Count(generated, "userFiles:"); n != 1 || !strings.Contains(generated, "- lemano\n") || !strings.Contains(generated, "preset: false\n") ||
		!strings.Contains(generated, "- .lemano-e2e\n") {
		t.Errorf("the file should carry the user files of lab-debian-12 and no other:\n%s", generated)
	}
	names := targetNames(t, out)
	hashed := names["Lab_Debian_12"]
	if hashed == "" || hashed == "lab-debian-12" || !strings.HasPrefix(hashed, "lab-debian-12-") || names["lab-debian-12"] != "lab-debian-12" {
		t.Fatalf("names = %v, want the collision to keep lab-debian-12 and give Lab_Debian_12 a hashed name", names)
	}
	if _, ok := names["win-01"]; ok {
		t.Error("the winrm host was imported")
	}

	// Discover the imported targets.
	for _, name := range []string{"lab-debian-12", hashed, "vault-user"} {
		if res := e.discover(0, name, "--accept-new-host-key"); res.Privilege != "root" {
			t.Errorf("%s: privilege %q", name, res.Privilege)
		}
	}
	if got := e.target("lab-debian-12").Spec.Connector.Timeouts.Connect; got != "42s" {
		t.Errorf("lab-debian-12 connect timeout = %q, want 42s", got)
	}
	if uf := e.target("lab-debian-12").Spec.Discovery.UserFiles; uf == nil || !slices.Equal(uf.Users, []string{"lemano"}) || uf.Preset || !slices.Equal(uf.Paths, []string{".lemano-e2e"}) {
		t.Errorf("lab-debian-12 user files = %+v, want lemano, no preset, .lemano-e2e", uf)
	}
	if e.target(hashed).Spec.Discovery.UserFiles != nil {
		t.Errorf("%s has user files the inventory does not give it", hashed)
	}
	if got := e.target(hashed).Spec.Connector.Timeouts.Connect; got != "10s" {
		t.Errorf("%s connect timeout = %q, want the default 10s", hashed, got)
	}
	if res := e.discover(0, hashed); res.Connection == nil || res.Connection.Port != 22 || res.Connection.Host != other.conn.Host {
		t.Errorf("the templated host and port: %+v", res.Connection)
	}
	behind := e.discover(0, "behind", "--accept-new-host-key")
	if c := behind.Connection; c == nil || len(c.Jumps) != 1 || c.Jumps[0] != "lemano@"+jump.bastion+":22" {
		t.Errorf("through the bastion: %+v", behind.Connection)
	}
	if !e.knownHostsHas(jump.bastion+":22") || !e.knownHostsHas(jump.behind+":22") {
		t.Error("the bastion's and the host's keys should be pinned")
	}

	// The password host: no key, the login password and the sudo password
	// come from the inventory, which is asked at each run.
	pw := e.discover(0, "lab-pw", "--accept-new-host-key")
	if pw.Privilege != "root" || pw.Connection == nil || pw.Connection.Password != "ansible" || pw.Connection.SudoPassword != "ansible" {
		t.Errorf("lab-pw: privilege %q, connection %+v; want root with both passwords from ansible", pw.Privilege, pw.Connection)
	}
	human := e.expect(0, "target", "show", "lab-pw")
	for _, want := range []string{"logged in with the password (ansible)", "sudo with the sudo password (ansible)"} {
		if !strings.Contains(human.Stdout, want) {
			t.Errorf("target show lacks %q:\n%s", want, human.Stdout)
		}
	}

	// Select by group.
	byGroup := decode[discoverOutput](t, e.expect(0, "discover", "-l", "ansible.lemano.pw=true", "-f", e.targetsDir, "-o", "json"))
	if len(byGroup.Results) != 1 || byGroup.Results[0].Target != "lab-pw" {
		t.Errorf("by group: %+v", byGroup.Results)
	}

	// Change the inventory: a host is gone, one is new. A second import
	// reports them; without --prune the gone host stays in the file.
	w.write("hosts.yml", inventory(false, hostEntry("new-01", "ansible_host: "+third.conn.Host)))
	again := decode[importReport](t, e.expect(0, "ansible", "import", "-i", w.inv, "--out", out, "-o", "json"))
	if len(again.Added) != 1 || again.Added[0] != "new-01" || len(again.Removed) != 1 || again.Removed[0] != "vault-user" {
		t.Errorf("re-import: added %v, removed %v", again.Added, again.Removed)
	}
	if !strings.Contains(readFile(t, out), "name: vault-user") {
		t.Error("the gone host was dropped without --prune")
	}
	pruned := decode[importReport](t, e.expect(0, "ansible", "import", "-i", w.inv, "--out", out, "--prune", "-o", "json"))
	if !pruned.Pruned || strings.Contains(readFile(t, out), "name: vault-user") {
		t.Errorf("--prune: %+v", pruned)
	}
	e.discover(0, "new-01", "--accept-new-host-key")
	e.discover(0, "lab-pw")

	// A hand-written file is never touched.
	hand := filepath.Join(e.targetsDir, "mine.yaml")
	const mine = "apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: mine\nspec:\n  connector:\n    type: ssh\n    host: 192.0.2.50\n"
	if err := os.WriteFile(hand, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := e.run("ansible", "import", "-i", w.inv, "--out", hand); r.Code == 0 {
		t.Error("an import overwrote a file it did not generate")
	}
	if readFile(t, hand) != mine {
		t.Error("the hand-written file was changed")
	}

	w.scan(secretValues)
	w.assertNothingRecorded()
}

// TestAnsiblePasswordIsAskedAtEachRun changes what the inventory says
// after the import, and checks that the next run follows it: the password
// is not copied anywhere, and a password Ansible cannot give is a clear
// credential error that names the host and the variable.
func TestAnsiblePasswordIsAskedAtEachRun(t *testing.T) {
	t.Parallel()
	requireAnsible(t)
	pwlab := newPasswordLab2(t)
	e := newEnv(t)
	e.initStore()
	w := newAnsibleProjectWorld(t, e)

	inventory := func(login, sudo string) string {
		vars := []string{"ansible_host: " + pwlab.address, "ansible_user: lemano"}
		if login != "" {
			vars = append(vars, w.vaulted(0, "ansible_password", login))
		}
		if sudo != "" {
			vars = append(vars, w.vaulted(0, "ansible_become_password", sudo))
		}
		return "all:\n  children:\n    pw:\n      hosts:\n" + hostEntry("lab-pw", vars...)
	}
	wrong := randomHex(t, 12)
	secretValues := secrets{"the lab host's password": pwlab.password, "a wrong password": wrong, "the vault password": w.vaultPass}

	// Imported from the project's folder, without -i, and with the
	// configuration found there: the references name the configuration
	// file, not an inventory (Ansible finds the one its configuration
	// names, a path relative to it), and the passwords are then asked from
	// the test's home, a folder that has no ansible.cfg and where the
	// configuration's relative paths mean nothing.
	w.write("hosts.yml", inventory(pwlab.password, pwlab.password))
	out := filepath.Join(e.targetsDir, "ansible-hosts.yaml")
	if r := e.runIn(w.dir, "ansible", "import", "--out", out); r.Code != 0 {
		t.Fatalf("import: exit %d\n%s", r.Code, r.output())
	}
	if generated := readFile(t, out); !strings.Contains(generated, "password: ansible://lab-pw?config=../ansible/ansible.cfg\n") ||
		!strings.Contains(generated, "sudoPassword: ansible://lab-pw?config=../ansible/ansible.cfg\n") || strings.Contains(generated, "inventory=") {
		t.Errorf("the references should name the configuration file and no inventory:\n%s", generated)
	}
	if e.home == w.dir {
		t.Fatal("the test needs two folders")
	}
	if res := e.discover(0, "lab-pw", "--accept-new-host-key"); res.Privilege != "root" {
		t.Fatalf("privilege %q", res.Privilege)
	}

	// The inventory now has another login password: the next run uses it,
	// and the server refuses it.
	w.write("hosts.yml", inventory(wrong, pwlab.password))
	res := e.discover(3, "lab-pw")
	if res.Error == nil || !strings.Contains(res.Error.Message, "the password (ansible)") {
		t.Errorf("a wrong password: %+v", res.Error)
	}

	// No vault password, or a wrong one: a credential error that names the
	// host and the variables, says what is wrong, and shows none of the
	// values.
	w.write("hosts.yml", inventory(pwlab.password, pwlab.password))
	moved := w.vaultFile + ".away"
	for _, tc := range []struct {
		name  string
		setup func()
		want  string
	}{
		{"the vault password file is missing", func() {
			if err := os.Rename(w.vaultFile, moved); err != nil {
				t.Fatal(err)
			}
		}, "cannot use the vault password file"},
		{"the vault password is wrong", func() {
			w.write("vault-pass", randomHex(t, 16)+"\n")
		}, "does not decrypt it"},
		{"no vault password is configured", func() { w.config("") }, "has no vault password"},
	} {
		tc.setup()
		res = e.discover(3, "lab-pw")
		if res.Error == nil {
			t.Fatalf("%s: no error", tc.name)
		}
		for _, want := range []string{"host lab-pw", "ansible_password", tc.want} {
			if !strings.Contains(res.Error.Message, want) {
				t.Errorf("%s: the error lacks %q: %s", tc.name, want, res.Error.Message)
			}
		}
		// Put everything back.
		if _, err := os.Stat(moved); err == nil {
			if err := os.Rename(moved, w.vaultFile); err != nil {
				t.Fatal(err)
			}
		}
		w.write("vault-pass", w.vaultPass+"\n")
		w.config(w.vaultFile)
		e.discover(0, "lab-pw")
	}

	// The sudo password is gone from the inventory: the login works, the
	// pass runs as the login user and is partial, and the error names the
	// variable.
	w.write("hosts.yml", inventory(pwlab.password, ""))
	partial := e.discover(7, "lab-pw")
	named := false
	for _, pe := range partial.Errors {
		named = named || (strings.Contains(pe.Message, "ansible_become_password") && strings.Contains(pe.Message, "host lab-pw"))
	}
	if !named {
		t.Errorf("without a sudo password: errors %+v", partial.Errors)
	}

	w.scan(secretValues)
	w.assertNothingRecorded()
}

// TestAnsibleReferenceWithoutAnsible needs no Ansible: without it on PATH
// a target with an ansible:// password fails with a credential error that
// names the host and the variables, and a sudo password the same way in the
// pass's errors.
func TestAnsibleReferenceWithoutAnsible(t *testing.T) {
	t.Parallel()
	requireOpenSSH(t)
	l := newPasswordLab2(t)
	e := newEnv(t)
	e.initStore()

	// A PATH that has the OpenSSH client and nothing else.
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(ssh, filepath.Join(bin, "ssh")); err != nil {
		t.Skipf("cannot link ssh: %v", err)
	}
	e.setenv("PATH", bin)

	e.writeRawTarget("pw", l.address, "user: lemano", "password: ansible://lab-pw?inventory=hosts.yml")
	res := e.discover(3, "pw", "--accept-new-host-key")
	if res.Error == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"host lab-pw", "ansible_ssh_password, ansible_ssh_pass, ansible_password", "ansible was not found on PATH"} {
		if !strings.Contains(res.Error.Message, want) {
			t.Errorf("the error lacks %q: %s", want, res.Error.Message)
		}
	}

	e.writeRawTarget("pw", l.address, "user: lemano", "password: file:"+l.file, "sudoPassword: ansible://lab-pw?inventory=hosts.yml")
	partial := e.discover(7, "pw")
	named := false
	for _, pe := range partial.Errors {
		named = named || (strings.Contains(pe.Message, "ansible was not found on PATH") && strings.Contains(pe.Message, "ansible_become_password"))
	}
	if !named {
		t.Errorf("sudo password: errors %+v", partial.Errors)
	}
	e.noPassword(l.password)
}

// runIn runs the binary in another folder than the test's home.
func (e *env) runIn(dir string, args ...string) result {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), runTimeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := e.command(ctx, args)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	r := result{Code: codeOf(e.t, cmd.Run()), Stdout: stdout.String(), Stderr: stderr.String()}
	e.record(args, r)
	e.t.Logf("lemano %s (in %s): exit %d in %s\n%s%s", strings.Join(args, " "), dir, r.Code, time.Since(start).Round(100*time.Millisecond), r.Stdout, r.Stderr)
	return r
}

// TestAnsiblePasswordsCostOneRunOfAnsible needs no Ansible, only a stand-in
// that counts how often it is run: a pass whose login and sudo passwords
// both come from the same inventory asks Ansible once, in the folder of the
// configuration file the reference names, with that file as ANSIBLE_CONFIG.
func TestAnsiblePasswordsCostOneRunOfAnsible(t *testing.T) {
	t.Parallel()
	requireOpenSSH(t)
	l := newPasswordLab(t)
	e := newEnv(t)
	e.initStore()

	project := t.TempDir()
	cfg := filepath.Join(project, "ansible.cfg")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(project, "calls")
	enc := base64.StdEncoding.EncodeToString([]byte(l.password))
	fake := fmt.Sprintf("#!/bin/sh\nprintf '%%s|%%s\\n' \"$ANSIBLE_CONFIG\" \"$(pwd)\" >> %s\n"+
		"printf 'lab-pw | SUCCESS => {\\n    \"msg\": \"lemano-password:%s:%s\"\\n}\\n'\n", calls, enc, enc)
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(ssh, filepath.Join(bin, "ssh")); err != nil {
		t.Skipf("cannot link ssh: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ansible"), []byte(fake), 0o700); err != nil { //nolint:gosec // a stand-in program, which must be executable
		t.Fatal(err)
	}
	e.setenv("PATH", bin)

	ref := "ansible://lab-pw?config=" + cfg + "&inventory=" + filepath.Join(project, "hosts.yml")
	e.writeRawTarget("pw", l.address, "user: lemano", "password: '"+ref+"'", "sudoPassword: '"+ref+"'")
	res := e.discover(0, "pw", "--accept-new-host-key")
	if res.Privilege != "root" || res.Connection == nil || res.Connection.Password != "ansible" || res.Connection.SudoPassword != "ansible" {
		t.Errorf("privilege %q, connection %+v; want root with both passwords from ansible", res.Privilege, res.Connection)
	}
	got := strings.Split(strings.TrimSpace(readFile(t, calls)), "\n")
	if len(got) != 1 {
		t.Fatalf("Ansible ran %d times for one pass: %q", len(got), got)
	}
	wantDir, _ := filepath.EvalSymlinks(project)
	if cfgSeen, dirSeen, _ := strings.Cut(got[0], "|"); cfgSeen != cfg || (dirSeen != project && dirSeen != wantDir) {
		t.Errorf("Ansible ran as %q; want ANSIBLE_CONFIG=%s in %s", got[0], cfg, project)
	}
	e.noPassword(l.password)
}

// TestAnsiblePasswordPrecedenceIsAnsibles sets a host's password variables
// to different values, with only one holding the right password, and checks
// that Lemano uses the one that Ansible uses. What Ansible uses is observed,
// not assumed: for the login by logging in to the lab's password host with
// Ansible itself, and for sudo by having Ansible's sudo plugin send its
// password to a stand-in program that records it.
func TestAnsiblePasswordPrecedenceIsAnsibles(t *testing.T) {
	t.Parallel()
	requireAnsible(t)
	pwlab := newPasswordLab2(t)
	e := newEnv(t)
	e.initStore()
	w := newAnsibleWorld(t, e)

	loginVars := []string{"ansible_password", "ansible_ssh_pass", "ansible_ssh_password"}
	sudoVars := []string{"ansible_become_password", "ansible_become_pass", "ansible_sudo_pass"}
	// hostVars gives the variables of the password host: each of vars holds
	// the password if it is right, else a made-up one.
	hostVars := func(right string, vars ...string) []string {
		var out []string
		for _, v := range vars {
			value := "wrong-" + randomHex(t, 8)
			if v == right {
				value = pwlab.password
			}
			out = append(out, v+": "+value)
		}
		return out
	}
	write := func(name string, vars ...string) {
		w.write(name, "all:\n  hosts:\n"+hostEntry("lab-pw", append([]string{"ansible_host: " + pwlab.address, "ansible_user: lemano"}, vars...)...))
	}

	// What Ansible does with the login variables: which of them, when it
	// alone holds the right password, logs in.
	sshArgs := "ansible_ssh_common_args: \"-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o PreferredAuthentications=password,keyboard-interactive -o PubkeyAuthentication=no\""
	var ansibleLogin []string
	for _, v := range loginVars {
		write("observe.yml", append(hostVars(v, loginVars...), sshArgs)...)
		out, _ := w.try([]string{"ANSIBLE_STDOUT_CALLBACK=minimal", "ANSIBLE_LOG_PATH=/dev/null"}, "", "ansible", "lab-pw", "-i", "observe.yml", "-m", "raw", "-a", "echo LOGIN-OK")
		if strings.Contains("\n"+out, "\nLOGIN-OK") {
			ansibleLogin = append(ansibleLogin, v)
		}
	}
	if len(ansibleLogin) != 1 {
		t.Fatalf("Ansible logged in with the right password in %v, want exactly one of %v", ansibleLogin, loginVars)
	}

	// What Ansible's sudo plugin sends when all its variables are set: a
	// stand-in for sudo reads the password the way sudo would and records it.
	w.write("fakesudo", "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -p) prompt=\"$2\"; shift 2;; -u) shift 2;; -*) shift;; *) break;; esac; done\n"+
		"printf '%s' \"$prompt\"\nIFS= read -r pw\nprintf '%s' \"$pw\" > "+filepath.Join(w.dir, "sent")+"\nexec \"$@\"\n")
	if err := os.Chmod(filepath.Join(w.dir, "fakesudo"), 0o700); err != nil { //nolint:gosec // a stand-in program, which must be executable
		t.Fatal(err)
	}
	var markers []string
	for _, v := range sudoVars {
		markers = append(markers, v+": marker-"+v)
	}
	w.write("sudo.yml", "all:\n  hosts:\n"+hostEntry("obs", append([]string{"ansible_connection: local", "ansible_become: true",
		"ansible_become_user: nobody", "ansible_become_exe: " + filepath.Join(w.dir, "fakesudo")}, markers...)...))
	w.command([]string{"ANSIBLE_STDOUT_CALLBACK=minimal", "ANSIBLE_LOG_PATH=/dev/null"}, "", "ansible", "obs", "-i", "sudo.yml", "-b", "-m", "raw", "-a", "true")
	sent := strings.TrimPrefix(readFile(t, filepath.Join(w.dir, "sent")), "marker-")
	if !slices.Contains(sudoVars, sent) {
		t.Fatalf("Ansible's sudo plugin sent %q, which is none of the variables", sent)
	}
	ansibleSudo := sent

	// Import once, with both passwords set, then change the variables
	// between runs: the references are asked again each time.
	out := filepath.Join(e.targetsDir, "ansible-hosts.yaml")
	write("hosts.yml", "ansible_password: "+pwlab.password, "ansible_become_password: "+pwlab.password)
	e.expect(0, "ansible", "import", "-i", filepath.Join(w.dir, "hosts.yml"), "--out", out)

	for _, v := range loginVars {
		write("hosts.yml", append(hostVars(v, loginVars...), "ansible_become_password: "+pwlab.password)...)
		code := 3
		if v == ansibleLogin[0] {
			code = 0
		}
		res := e.discover(code, "lab-pw", "--accept-new-host-key")
		if code == 0 && res.Privilege != "root" {
			t.Errorf("login with %s: privilege %q", v, res.Privilege)
		}
		if code != 0 && (res.Error == nil || !strings.Contains(res.Error.Message, "the password (ansible)")) {
			t.Errorf("login with %s: %+v", v, res.Error)
		}
	}
	for _, v := range sudoVars {
		write("hosts.yml", append(hostVars(v, sudoVars...), ansibleLogin[0]+": "+pwlab.password)...)
		code := 7
		if v == ansibleSudo {
			code = 0
		}
		res := e.discover(code, "lab-pw")
		if (code == 0) != (res.Privilege == "root") {
			t.Errorf("sudo with %s: privilege %q, exit %d", v, res.Privilege, code)
		}
	}
	t.Logf("Ansible's login password is %s and its sudo password is %s; Lemano agreed on all six runs", ansibleLogin[0], ansibleSudo)
}

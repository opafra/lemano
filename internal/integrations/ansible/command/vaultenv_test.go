// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible"
	"github.com/opafra/lemano/internal/term"
)

// vaultApp is a wrapApp that records the environment the core is given
// and reads the vault settings from cfg.
func vaultApp(t *testing.T, cfg ansible.VaultConfig, env *[]string, query *ansible.Query) *app {
	t.Helper()
	var limit string
	var core []string
	a := wrapApp(t, &limit, &core)
	read := a.opts.ReadInventory
	a.opts.ReadInventory = func(ctx context.Context, q ansible.Query, cwd, home string) (*ansible.Result, error) {
		*query = q
		return read(ctx, q, cwd, home)
	}
	a.opts.RunCore = func(_ context.Context, args, e []string) error {
		core = args
		*env = slices.Clone(e)
		return nil
	}
	a.opts.ConfiguredVault = func(context.Context, string) ansible.VaultConfig { return cfg }
	return a
}

func listOf(t *testing.T, env []string) string {
	t.Helper()
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, ansible.VaultIdentityListVar+"="); ok {
			return v
		}
	}
	t.Fatalf("no %s in %v", ansible.VaultIdentityListVar, env)
	return ""
}

// The vault options reach every Ansible process below the core, in its
// environment alone: the identities already configured come first, ours
// after, paths are absolute, and the user's own password file variable is
// neither set nor changed.
func TestWrappedVaultReachesTheCoreEnvironment(t *testing.T) {
	t.Setenv("ANSIBLE_VAULT_PASSWORD_FILE", "/home/me/.vault")
	var env []string
	var q ansible.Query
	a := vaultApp(t, ansible.VaultConfig{IdentityList: []string{"dev@/etc/dev"}, Identity: "default"}, &env, &q)
	err := a.runWrapped(a.rootCommand(), "discover", []string{"-i", "h.yml", "--vault-password-file", "rel.pass", "--vault-id", "prod@/p/prod"})
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs("rel.pass")
	if got, want := listOf(t, env), "dev@/etc/dev,prod@/p/prod,default@"+abs; got != want {
		t.Errorf("list = %q, want %q", got, want)
	}
	for _, e := range env {
		if strings.HasPrefix(e, "ANSIBLE_VAULT_PASSWORD_FILE=") {
			t.Errorf("the password file variable was set: %s", e)
		}
	}
	if got := os.Getenv("ANSIBLE_VAULT_PASSWORD_FILE"); got != "/home/me/.vault" {
		t.Errorf("the user's variable changed to %q", got)
	}
	if !slices.Equal(q.VaultPasswordFiles, []string{"rel.pass"}) || !slices.Equal(q.VaultIDs, []string{"prod@/p/prod"}) {
		t.Errorf("inventory read with %+v", q)
	}
}

// Without a vault option, nothing is added to the environment.
func TestWrappedWithoutVaultOptionsAddsNothing(t *testing.T) {
	env := []string{"sentinel"}
	var q ansible.Query
	a := vaultApp(t, ansible.VaultConfig{Identity: "default"}, &env, &q)
	if err := a.runWrapped(a.rootCommand(), "discover", []string{"-i", "h.yml"}); err != nil {
		t.Fatal(err)
	}
	if len(env) != 0 {
		t.Errorf("env = %v", env)
	}
}

// A comma in a value, and a prompt identity, are usage errors that start
// nothing.
func TestWrappedVaultRefusals(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--vault-password-file", "/tmp/a,b"}, "comma"},
		{[]string{"--vault-id", "x@/tmp/a,b"}, "comma"},
		{[]string{"--vault-id", "prod@prompt"}, "--ask-vault-pass"},
		{[]string{"--vault-id", "prod@prompt_ask_vault_pass"}, "--ask-vault-pass"},
		{[]string{"--vault-id", "prompt_ask_vault_pass"}, "--ask-vault-pass"},
		{[]string{"--vault-id", "prompt"}, "--ask-vault-pass"},
	} {
		var env []string
		var q ansible.Query
		a := vaultApp(t, ansible.VaultConfig{Identity: "default"}, &env, &q)
		called := false
		a.opts.RunCore = func(context.Context, []string, []string) error { called = true; return nil }
		err := a.runWrapped(a.rootCommand(), "discover", append([]string{"-i", "h.yml"}, tc.args...))
		if exitCode(err) != ExitUsage || err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: %v (exit %d)", tc.args, err, exitCode(err))
		}
		if called {
			t.Errorf("%v: the core ran", tc.args)
		}
	}
}

const askedPassword = "correct-horse-battery-staple"

// -J asks once, writes a script with no secret in it, and the password is
// in the environment of the processes alone: on no command line, in no
// file, and gone with the script when the command ends.
func TestWrappedAskVaultPass(t *testing.T) {
	var env []string
	var q ansible.Query
	a := vaultApp(t, ansible.VaultConfig{Identity: "default"}, &env, &q)
	asked := 0
	a.opts.ReadPassword = func(string) ([]byte, error) {
		asked++
		return []byte(askedPassword), nil
	}
	var script string
	var args []string
	a.opts.RunCore = func(_ context.Context, coreArgs, e []string) error {
		args = slices.Clone(coreArgs)
		script = strings.TrimPrefix(strings.Split(listOf(t, e), ",")[0], "default@")
		info, err := os.Stat(script)
		if err != nil {
			t.Fatalf("the script: %v", err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("script mode %v", info.Mode().Perm())
		}
		if dir, err := os.Stat(filepath.Dir(script)); err != nil || dir.Mode().Perm() != 0o700 {
			t.Errorf("script folder: %v, %v", dir, err)
		}
		if strings.HasSuffix(script, "-client") {
			t.Errorf("a script named %s would be taken for a client script", script)
		}
		body, _ := os.ReadFile(script) //nolint:gosec // the script this test made
		if bytes.Contains(body, []byte(askedPassword)) {
			t.Error("the script holds the password")
		}
		for _, x := range append(slices.Clone(coreArgs), e...) {
			if strings.Contains(x, askedPassword) {
				t.Errorf("the password is in %q", x)
			}
		}
		// What Ansible runs gives the password back from the variable.
		out, err := exec.Command(script).Output()
		if err != nil || strings.TrimSpace(string(out)) != askedPassword {
			t.Errorf("script printed %q, %v", out, err)
		}
		return nil
	}
	if err := a.runWrapped(a.rootCommand(), "discover", []string{"-i", "h.yml", "-J", "--detailed-exitcode"}); err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("asked %d times", asked)
	}
	if !slices.Equal(q.VaultPasswordFiles, []string{script}) {
		t.Errorf("the inventory was read with %v, want the script %s", q.VaultPasswordFiles, script)
	}
	if slices.Contains(args, "-J") || slices.Contains(args, "--ask-vault-pass") {
		t.Errorf("the core was given the option: %v", args)
	}
	if _, err := os.Stat(filepath.Dir(script)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the script folder is still there: %v", err)
	}
	if v, ok := os.LookupEnv(askVaultVar); ok {
		t.Errorf("%s is still set (%d bytes)", askVaultVar, len(v))
	}
}

// Without a terminal -J is a usage error that names the password file.
func TestWrappedAskVaultPassNeedsATerminal(t *testing.T) {
	var env []string
	var q ansible.Query
	a := vaultApp(t, ansible.VaultConfig{Identity: "default"}, &env, &q)
	a.opts.ReadPassword = func(string) ([]byte, error) { return nil, term.ErrNoTerminal }
	called := false
	a.opts.RunCore = func(context.Context, []string, []string) error { called = true; return nil }
	err := a.runWrapped(a.rootCommand(), "discover", []string{"-i", "h.yml", "--ask-vault-pass"})
	if exitCode(err) != ExitUsage || err == nil || !strings.Contains(err.Error(), "--vault-password-file") {
		t.Errorf("error %v (exit %d)", err, exitCode(err))
	}
	if called {
		t.Error("the core ran")
	}
}

func TestSplitArgsTakeTheAskOption(t *testing.T) {
	for _, flag := range []string{"-J", "--ask-vault-pass", "--ask-vault-password"} {
		w, err := splitWrapArgs([]string{"web1", flag, "-o", "json"})
		if err != nil || !w.askVault || !slices.Equal(w.flags, []string{"-o", "json"}) {
			t.Errorf("%s: %+v, %v", flag, w, err)
		}
		c, err := splitCheckArgs([]string{"site.yml", flag})
		if err != nil || !c.askVault || len(c.extra) != 0 {
			t.Errorf("check %s: %+v, %v", flag, c, err)
		}
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/integrations/ansible"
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
		{[]string{"--vault-id", "prod@prompt"}, "--vault-password-file"},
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

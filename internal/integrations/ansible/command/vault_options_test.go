// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"slices"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

func TestHostOutcome(t *testing.T) {
	for _, tc := range []struct {
		h    RecordHost
		want string
	}{
		{RecordHost{Host: "a"}, v1alpha1.RunOutcomeOK},
		{RecordHost{Host: "a", Failed: true}, v1alpha1.RunOutcomeFailed},
		{RecordHost{Host: "a", Unreachable: true}, v1alpha1.RunOutcomeUnreachable},
		{RecordHost{Host: "a", Failed: true, Unreachable: true}, v1alpha1.RunOutcomeUnreachable},
	} {
		if got := hostOutcome(tc.h); got != tc.want {
			t.Errorf("hostOutcome(%+v) = %q, want %q", tc.h, got, tc.want)
		}
	}
}

// discover, revert and end-trial take the vault options out of their
// arguments: lemano's own commands do not know them, and Ansible does.
func TestSplitWrapArgsVaultOptions(t *testing.T) {
	w, err := splitWrapArgs([]string{"-i", "h.yml", "--vault-id", "prod@pw", "--vault-password-file=.v", "--vault-pass-file", ".w", "web1", "-o", "json"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.vaultIDs, []string{"prod@pw"}) || !slices.Equal(w.vaultFiles, []string{".v", ".w"}) ||
		!slices.Equal(w.names, []string{"web1"}) || !slices.Equal(w.flags, []string{"-o", "json"}) {
		t.Errorf("split = %+v", w)
	}
	if _, err := splitWrapArgs([]string{"--vault-id"}); err == nil {
		t.Error("a --vault-id without a value was accepted")
	}
}

// The inventory of discover is read with the vault options given, and the
// core command never sees them.
func TestWrappedDiscoverReadsTheInventoryWithTheVaultOptions(t *testing.T) {
	var limit string
	var core []string
	a := wrapApp(t, &limit, &core)
	var q ansible.Query
	read := a.opts.ReadInventory
	a.opts.ReadInventory = func(ctx context.Context, got ansible.Query, cwd, home string) (*ansible.Result, error) {
		q = got
		return read(ctx, got, cwd, home)
	}
	if err := a.runWrapped(a.rootCommand(), "discover", []string{"-i", "h.yml", "--vault-password-file", ".v", "--vault-id=p@.w", "--detailed-exitcode"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(q.VaultPasswordFiles, []string{".v"}) || !slices.Equal(q.VaultIDs, []string{"p@.w"}) {
		t.Errorf("the inventory was read with %+v", q)
	}
	for _, arg := range core {
		if arg == ".v" || arg == "--vault-id=p@.w" || arg == "--vault-password-file" {
			t.Errorf("the core command was given a vault option: %v", core)
		}
	}
}

// check passes the vault options to the inventory read as well as to
// ansible-playbook.
func TestCheckVaultOptionsReachTheInventory(t *testing.T) {
	ca, err := splitCheckArgs([]string{"site.yml", "-i", "h.yml", "--vault-password-file", ".v", "--vault-id=p@.w"})
	if err != nil {
		t.Fatal(err)
	}
	v := vaultOf(ca.extra)
	q := v.query(ansible.Query{Inventories: ca.inventories})
	if !slices.Equal(q.VaultPasswordFiles, []string{".v"}) || !slices.Equal(q.VaultIDs, []string{"p@.w"}) {
		t.Errorf("query = %+v", q)
	}
}

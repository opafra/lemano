// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

func TestSplitWrapArgs(t *testing.T) {
	w, err := splitWrapArgs([]string{"-i", "a.yml", "--inventory=b.yml", "-ic.yml", "web1", "--to", "3", "-o", "json",
		"/etc/x", "--auto-approve", "--trial=5m"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.inventories, []string{"a.yml", "b.yml", "c.yml"}) ||
		!slices.Equal(w.names, []string{"web1", "/etc/x"}) ||
		!slices.Equal(w.flags, []string{"--to", "3", "-o", "json", "--auto-approve", "--trial=5m"}) {
		t.Errorf("split = %+v", w)
	}
	for _, args := range [][]string{{"-f", "x"}, {"--filename=x"}, {"-fx"}, {"-i"}} {
		if _, err := splitWrapArgs(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
}

// wrapApp is an app whose inventory has web1 and web2, recording the
// limit it was read with and the core command it ran.
func wrapApp(t *testing.T, limit *string, core *[]string) *app {
	t.Helper()
	return &app{opts: Options{
		Stderr:    &bytes.Buffer{},
		NewClient: func() (client.Interface, error) { return &recordFake{}, nil },
		ReadInventory: func(_ context.Context, q ansible.Query, _, _ string) (*ansible.Result, error) {
			l := q.Limit
			*limit = l
			return &ansible.Result{Hosts: []ansible.Host{{Name: "web1", Inventory: "web1"}, {Name: "web2", Inventory: "web2"}}}, nil
		},
		RunCore: func(_ context.Context, args []string, _ []string) error {
			*core = append([]string(nil), args...)
			return nil
		},
		// Defaults, whatever Ansible the test machine has.
		ConfiguredVault: func(context.Context, string) ansible.VaultConfig {
			return ansible.VaultConfig{Identity: "default"}
		},
	}}
}

// TestWrappedLimit: --limit goes to Ansible's own host selection; -l
// keeps lemano's meaning; revert and end-trial take one host and refuse
// it.
func TestWrappedLimit(t *testing.T) {
	var limit string
	var core []string
	a := wrapApp(t, &limit, &core)
	if err := a.runWrapped(a.rootCommand(), "discover", []string{"--limit", "web:!db*", "-l", "env=prod"}); err != nil {
		t.Fatal(err)
	}
	if limit != "web:!db*" || !slices.Equal(core[5:], []string{"-l", "env=prod"}) {
		t.Errorf("limit %q, core %v", limit, core)
	}
	if err := a.runWrapped(a.rootCommand(), "discover", []string{"--limit=web:&eu"}); err != nil || limit != "web:&eu" {
		t.Errorf("--limit=: %v, limit %q", err, limit)
	}
	for _, verb := range []string{"revert", "end-trial"} {
		if code := exitCode(a.runWrapped(a.rootCommand(), verb, []string{"web1", "--limit", "x"})); code != ExitUsage {
			t.Errorf("%s with --limit: exit %d", verb, code)
		}
	}
}

// TestWrappedEndTrial: end-trial runs the core's target end-trial on the
// one host named, with its --trial value kept beside its flag.
func TestWrappedEndTrial(t *testing.T) {
	var limit string
	var core []string
	a := wrapApp(t, &limit, &core)
	if err := a.runWrapped(a.rootCommand(), "end-trial", []string{"-i", "h.yml", "web2", "--undo", "--trial", "trial-1"}); err != nil {
		t.Fatal(err)
	}
	if len(core) < 4 {
		t.Fatalf("core %v", core)
	}
	want := []string{"target", "end-trial", "-f", core[3], "web2", "--undo", "--trial", "trial-1"}
	if !slices.Equal(core, want) {
		t.Errorf("core %v, want %v", core, want)
	}
}

// TestWrappedDiscoverRunsTheCore: the hosts' target files are built in a
// private folder and lemano discover runs on them with the user's flags,
// its exit code given back; the folder is gone afterwards.
func TestWrappedDiscoverRunsTheCore(t *testing.T) {
	var got []string
	var folder string
	var stderr bytes.Buffer
	a := &app{opts: Options{
		Stderr:    &stderr,
		NewClient: func() (client.Interface, error) { return &recordFake{}, nil },
		ReadInventory: func(_ context.Context, q ansible.Query, _, _ string) (*ansible.Result, error) {
			invs := q.Inventories
			if !slices.Equal(invs, []string{"hosts.yml"}) {
				t.Errorf("inventories %v", invs)
			}
			return &ansible.Result{
				Hosts:   []ansible.Host{{Name: "web1", Inventory: "web1"}, {Name: "web2", Inventory: "web2"}},
				Skipped: []ansible.Skip{{Host: "local", Kind: ansible.SkipNotSSH, Reason: "ansible_connection is local"}},
			}, nil
		},
		RunCore: func(_ context.Context, args []string, _ []string) error {
			got = args
			folder = args[2]
			info, err := os.Stat(folder)
			if err != nil || info.Mode().Perm() != 0o700 {
				t.Errorf("folder %s: %v %v", folder, info, err)
			}
			if _, err := os.Stat(filepath.Join(folder, "web1.yaml")); err != nil {
				t.Error(err)
			}
			return &exitError{code: 8}
		},
	}}
	code := exitCode(a.runWrapped(a.rootCommand(), "discover", []string{"-i", "hosts.yml", "--detailed-exitcode"}))
	if code != 8 {
		t.Errorf("exit %d, want the core's 8", code)
	}
	want := []string{"discover", "-f", folder, "web1", "web2", "--detailed-exitcode"}
	if !slices.Equal(got, want) {
		t.Errorf("core args %v, want %v", got, want)
	}
	if _, err := os.Stat(folder); err == nil {
		t.Error("the folder of target files is left behind")
	}
	if !strings.Contains(stderr.String(), "local not read: not an SSH host") {
		t.Errorf("stderr %q", stderr.String())
	}
}

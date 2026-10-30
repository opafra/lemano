// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

func TestSplitCodifyArgs(t *testing.T) {
	c, err := splitCodifyArgs([]string{"site.yml", "-i", "hosts.yml", "--only", "htop", "--skip=Package/vim", "--only",
		"/etc/a.conf", "--out", "x.patch", "-e", "v=1"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.only, []string{"htop", "/etc/a.conf"}) || !slices.Equal(c.skip, []string{"Package/vim"}) || c.out != "x.patch" ||
		!slices.Equal(c.check.playbooks, []string{"site.yml"}) || !slices.Equal(c.check.extra, []string{"-e", "v=1"}) {
		t.Errorf("split = %+v", c)
	}
	for _, args := range [][]string{{"site.yml", "--out", "a", "--write"}, {"site.yml", "-o", "json"}, {"site.yml", "--only"}} {
		if _, err := splitCodifyArgs(args); err == nil {
			t.Errorf("%v: accepted", args)
		}
	}
}

// The revert offered is to the generation of the newest recorded Ansible
// run that wrote one.
func TestLastRunGeneration(t *testing.T) {
	g := func(n int64) *int64 { return &n }
	runs := []v1alpha1.RunPass{{Tool: "ansible", Generation: g(3)}, {Tool: "other", Generation: g(5)}, {Tool: "ansible", Generation: g(7)},
		{Tool: "ansible"}}
	if n, ok := lastRunGeneration(runs); !ok || n != 7 {
		t.Errorf("got %d, %v", n, ok)
	}
	if _, ok := lastRunGeneration(runs[1:2]); ok {
		t.Error("a run of another tool was offered")
	}
}

// An existing --out file is refused before anything runs.
func TestCodifyRefusesAnExistingOut(t *testing.T) {
	out := filepath.Join(t.TempDir(), "x.patch")
	if err := os.WriteFile(out, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ran := false
	a := &app{opts: Options{Scan: func(context.Context, ansible.ScanRequest, string) (*ansible.ScanResult, error) {
		ran = true
		return &ansible.ScanResult{}, nil
	}}}
	err := a.runCodify(t.Context(), []string{"site.yml", "--out", out})
	var ue *usageError
	if !errors.As(err, &ue) || ran {
		t.Errorf("err = %v, ran = %v", err, ran)
	}
	if b, _ := os.ReadFile(out); string(b) != "mine\n" { //nolint:gosec // the test's own file
		t.Error("the existing file was changed")
	}
}

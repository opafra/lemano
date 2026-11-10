// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const checkoutCommit = "4d25fea48a6ccb9ca9835cf0475e5c0f90fe4e8a"

func checkoutItem(remote string, changed int) map[string]any {
	st := map[string]any{"vcs": "git", "branch": "main", "commit": checkoutCommit, "trackedFiles": float64(40),
		"changedFiles": float64(changed), "localChanges": "read"}
	if remote != "" {
		st["remote"] = remote
	}
	return st
}

func TestGitTaskClaimsTheCheckout(t *testing.T) {
	claims, why := Claims(TaskResult{Name: "Clone", Action: "ansible.builtin.git", Args: map[string]string{"dest": "/etc/app/code/"}})
	if diff := cmp.Diff([]Claim{{Kind: "Checkout", ID: "/etc/app/code"}}, claims); diff != "" || why != "" {
		t.Errorf("claims (-want +got):\n%s\nwhy %q", diff, why)
	}
}

func TestCheckoutIsMeaningful(t *testing.T) {
	it := obj("Checkout", "/etc/app/code", checkoutItem("https://git.example.com/app.git", 2))
	m, why := Meaningful(&it, nil)
	if !m || why != "a version-control checkout, 2 tracked files changed in place" {
		t.Errorf("Meaningful = %v %q", m, why)
	}
}

// A checkout is exported as one git task at the host's commit; one with
// no remote is to copy by hand.
func TestExportCheckout(t *testing.T) {
	h := fixtureHost("web1")
	h.Objects.Items = append(h.Objects.Items,
		obj("Checkout", "/etc/app/code", checkoutItem("https://git.example.com/app.git", 0)),
		obj("Checkout", "/etc/local/code", checkoutItem("", 0)))
	p := mustExport(t, ExportOptions{}, h)
	tasks := string(p.Files["roles/checkouts/tasks/main.yml"])
	for _, s := range []string{"ansible.builtin.git:", "repo: '{{ item.repo }}'", "dest: '{{ item.dest }}'", "version: '{{ item.version }}'"} {
		if !strings.Contains(tasks, s) {
			t.Errorf("checkouts tasks lack %q:\n%s", s, tasks)
		}
	}
	hv := string(p.Files["host_vars/web1.yml"])
	for _, s := range []string{"dest: /etc/app/code", "repo: https://git.example.com/app.git", "version: " + checkoutCommit} {
		if !strings.Contains(hv, s) {
			t.Errorf("host_vars lack %q:\n%s", s, hv)
		}
	}
	if strings.Contains(hv, "/etc/local/code") {
		t.Error("a checkout with no remote is exported")
	}
	readme := string(p.Files["README.md"])
	if !strings.Contains(readme, "Checkout//etc/local/code: "+NotExportedCheckout) {
		t.Errorf("README does not list the checkout to copy by hand:\n%s", readme)
	}
	// The README says the new machine needs access to each repository, and
	// names the folder, never the address, which may carry a token.
	for _, s := range []string{"## Checkouts", "- web1: /etc/app/code\n", "deploy", "--skip-tags role_checkouts"} {
		if !strings.Contains(readme, s) {
			t.Errorf("README lacks %q:\n%s", s, readme)
		}
	}
	if strings.Contains(readme, "git.example.com") {
		t.Errorf("README names a repository address:\n%s", readme)
	}
	// The export's own tasks claim the checkout, so a check of the
	// export finds it in sync.
	found := false
	for _, task := range p.Tasks["web1"] {
		cl, _ := Claims(task)
		for _, c := range cl {
			found = found || c.Kind == "Checkout" && c.ID == "/etc/app/code"
		}
	}
	if !found {
		t.Error("no exported task claims the checkout")
	}
}

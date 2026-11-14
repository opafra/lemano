// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"strings"
	"testing"
)

// TestCommittedPagesAreCurrent fails when a page under docs/reference/cli
// differs from what the commands' help generates, is missing, or belongs
// to no command: run make docs and commit the result.
func TestCommittedPagesAreCurrent(t *testing.T) {
	if err := verify("../../docs/reference/cli", pages()); err != nil {
		t.Error(err)
	}
}

func TestPagesHoldWhatTheHelpSays(t *testing.T) {
	p := pages()
	for name, want := range map[string][]string{
		"lemano_revert.md":         {"# lemano revert", "lemano revert web-07 --to 12 --dry-run", "| `--auto-approve` |", "../lemano/exit-codes.md"},
		"lemano_ansible_check.md":  {"# lemano ansible check", "lemano ansible check site.yml"},
		"lemano_target_rekey.md":   {"# lemano target rekey", "--fingerprint"},
		"lemano_ansible_revert.md": {"# lemano ansible revert"},
	} {
		got, ok := p[name]
		if !ok {
			t.Errorf("no page %s", name)
			continue
		}
		for _, s := range want {
			if !strings.Contains(string(got), s) {
				t.Errorf("%s lacks %q", name, s)
			}
		}
	}
	// A hidden command and its flags have no page.
	for name, b := range p {
		if strings.Contains(name, "credential") || strings.Contains(name, "record") || strings.Contains(name, "check-results") {
			t.Errorf("page %s for a hidden command", name)
		}
		if strings.Contains(string(b), "approve-command") {
			t.Errorf("%s shows a hidden flag", name)
		}
	}
}

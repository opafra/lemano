// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strconv"
	"strings"
	"testing"
)

// TestColourOnATerminal runs the binary on a pseudo-terminal: its result and
// diff are coloured there, and not when the output goes to a pipe, when
// NO_COLOR is set or with --no-color. The tests of the other commands run
// with NO_COLOR set, so what they read is plain.
func TestColourOnATerminal(t *testing.T) {
	t.Parallel()
	leaseExclusive(t, hostRevertDebian)
	r := newRevertCLI(t, hostRevertDebian, "", nil)
	h := r.h.with(t)
	const file = "/etc/lemano-e2e-colour"
	h.cleanup("rm -f " + file)
	before := r.latest()
	h.root("printf 'one\\n' >" + file)
	// The terminal run is the one that finds the change.
	r.e.setenv("NO_COLOR", "")
	r.e.setenv("TERM", "xterm")
	disc := r.e.terminal(nil, "discover", r.name, "-f", r.e.targetsDir)
	t.Logf("discover on a terminal:\n%q", disc.Stdout)
	if !strings.Contains(disc.Stdout, "\x1b[33mchanged\x1b[0m") {
		t.Errorf("the result is not yellow on a terminal:\n%q", disc.Stdout)
	}
	diff := r.e.terminal(nil, "diff", r.name, strconv.FormatInt(before, 10), strconv.FormatInt(r.latest(), 10))
	t.Logf("diff on a terminal:\n%q", diff.Stdout)
	for _, want := range []string{"\x1b[1mObjects:\x1b[0m", "\x1b[32m  + File/" + file + "\x1b[0m"} {
		if !strings.Contains(diff.Stdout, want) {
			t.Errorf("the diff lacks %q on a terminal", want)
		}
	}

	// The plan of a revert that deletes the added file.
	plan := r.e.terminal(nil, "revert", r.name, "--to", strconv.FormatInt(before, 10), "-f", r.e.targetsDir, file, "--delete-added", "--dry-run")
	t.Logf("revert --dry-run on a terminal:\n%q", plan.Stdout)
	for _, want := range []string{"\x1b[1mFiles:\x1b[0m", "\x1b[31m  - " + file, "\x1b[1mPlan:\x1b[0m"} {
		if !strings.Contains(plan.Stdout, want) {
			t.Errorf("the plan lacks %q on a terminal", want)
		}
	}

	piped := r.e.expect(0, "diff", r.name, strconv.FormatInt(before, 10), strconv.FormatInt(r.latest(), 10))
	if strings.Contains(piped.Stdout, "\x1b[") {
		t.Errorf("a diff to a pipe has colour:\n%q", piped.Stdout)
	}
	if off := r.e.terminal(nil, "diff", r.name, strconv.FormatInt(before, 10), strconv.FormatInt(r.latest(), 10), "--no-color"); strings.Contains(off.Stdout, "\x1b[") {
		t.Errorf("--no-color on a terminal:\n%q", off.Stdout)
	}
	r.e.setenv("NO_COLOR", "1")
	if off := r.e.terminal(nil, "diff", r.name, strconv.FormatInt(before, 10), strconv.FormatInt(r.latest(), 10)); strings.Contains(off.Stdout, "\x1b[") {
		t.Errorf("NO_COLOR on a terminal:\n%q", off.Stdout)
	}
}

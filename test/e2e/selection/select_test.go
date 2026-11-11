// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"slices"
	"strings"
	"testing"
)

func TestGlob(t *testing.T) {
	cases := []struct {
		pattern, file string
		want          bool
	}{
		{"docs/**", "docs/a/b.md", true},
		{"docs/**", "docsx/a.md", false},
		{"**/*.md", "README.md", true},
		{"**/*.md", "a/b/c.md", true},
		{"internal/*.go", "internal/a.go", true},
		{"internal/*.go", "internal/x/a.go", false},
		{"kinds/{file,sysctl}/**", "kinds/sysctl/read.sh", true},
		{"kinds/{file,sysctl}/**", "kinds/user/read.sh", false},
		{"internal/engine/revert*.go", "internal/engine/revert_plan.go", true},
		{"a/**/b", "a/b", true},
		{"a/**/b", "a/x/y/b", true},
	}
	for _, c := range cases {
		re, err := globRegexp(c.pattern)
		if err != nil {
			t.Fatal(err)
		}
		if got := re.MatchString(c.file); got != c.want {
			t.Errorf("%q against %q: got %v, want %v", c.pattern, c.file, got, c.want)
		}
	}
	if _, err := globRegexp("a/{b"); err == nil {
		t.Error("an unmatched brace is accepted")
	}
}

func TestSelectDocsOnlySelectsNothing(t *testing.T) {
	sel, err := Select(testRoot(t), []string{"docs/guides/x.md", "README.md", "site/hugo.toml", "internal/cli/diff_test.go"}, Table)
	if err != nil {
		t.Fatal(err)
	}
	if sel.Full || len(sel.Tests) != 0 || sel.RunPattern() != "" {
		t.Errorf("selected %v (full %v), want nothing", sel.Tests, sel.Full)
	}
}

func TestSelectWriteStep(t *testing.T) {
	sel, err := Select(testRoot(t), []string{"internal/writestep/write.sh"}, Table)
	if err != nil {
		t.Fatal(err)
	}
	if sel.Full {
		t.Fatalf("the write step selected everything: %v", sel.FullBecause)
	}
	for _, want := range []string{"TestRevertDebian", "TestRevertCLILockout", "TestFirstDiscover"} {
		if !slices.Contains(sel.Tests, want) {
			t.Errorf("%s is not selected: %v", want, sel.Tests)
		}
	}
	for _, not := range []string{"TestAnsibleCheck", "TestCronRead"} {
		if slices.Contains(sel.Tests, not) {
			t.Errorf("%s is selected for the write step", not)
		}
	}
	if !strings.HasPrefix(sel.RunPattern(), "^(") {
		t.Errorf("run pattern %q", sel.RunPattern())
	}
}

func TestSelectUnclaimedFileRunsEverything(t *testing.T) {
	sel, err := Select(testRoot(t), []string{"internal/somewhere/new.go"}, Table)
	if err != nil {
		t.Fatal(err)
	}
	if !sel.Full || len(sel.Tests) != len(Table) || sel.RunPattern() != "." {
		t.Errorf("full %v, %d tests", sel.Full, len(sel.Tests))
	}
	if len(sel.FullBecause) != 1 || !strings.Contains(sel.FullBecause[0], "internal/somewhere/new.go") {
		t.Errorf("the reason does not name the file: %v", sel.FullBecause)
	}
}

func TestSelectLabAndModulesRunEverything(t *testing.T) {
	for _, f := range []string{"lab/compose.yaml", "go.mod"} {
		sel, err := Select(testRoot(t), []string{f}, Table)
		if err != nil {
			t.Fatal(err)
		}
		if !sel.Full {
			t.Errorf("%s does not run everything", f)
		}
	}
}

func TestSelectChangedTestFileSelectsItsTests(t *testing.T) {
	sel, err := Select(testRoot(t), []string{"test/e2e/cron_e2e_test.go"}, Table)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TestCronRead", "TestCronNoSudoHost", "TestCronHandChange"} {
		if !slices.Contains(sel.Tests, want) {
			t.Errorf("%s is not selected: %v", want, sel.Tests)
		}
	}
	if slices.Contains(sel.Tests, "TestMountRead") {
		t.Error("a test of another file is selected")
	}
}

func TestSelectChangedHelperSelectsItsUsers(t *testing.T) {
	// The helpers of the revert tests are used by tests of other files.
	sel, err := Select(testRoot(t), []string{"test/e2e/revert_e2e_test.go"}, Table)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TestRevertDebian", "TestRevertCLI"} {
		if !slices.Contains(sel.Tests, want) {
			t.Errorf("%s is not selected: %v", want, sel.Tests)
		}
	}
	if slices.Contains(sel.Tests, "TestMountRead") {
		t.Error("a test that does not use the helpers is selected")
	}
}

func TestSelectSharedCoreIsTheSmokeSet(t *testing.T) {
	sel, err := Select(testRoot(t), []string{"internal/discovery/frame.sh"}, Table)
	if err != nil {
		t.Fatal(err)
	}
	if sel.Full {
		t.Fatalf("the framing of a pass selected everything: %v", sel.FullBecause)
	}
	if len(sel.Tests) > smokeCount+4 {
		t.Errorf("the shared framing selects %d tests: %v", len(sel.Tests), sel.Tests)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A file without a final line break gets the line unified diffs carry,
// and the patch applies with the tools on PATH (git apply, patch -p1).
func TestPatchNoNewlineAtEnd(t *testing.T) {
	cases := []struct{ name, old, new string }{
		{"value changed, both without a break", "a: 1\nb: 2", "a: 1\nb: 3"},
		{"key added after a last line without a break", "a: 1\nb: 2", "a: 1\nb: 2\nc: 3\n"},
		{"first line changed, last without a break", "a: 1\nb: 2\nc: 3\nd: 4\ne: 5\nf: 6", "a: 9\nb: 2\nc: 3\nd: 4\ne: 5\nf: 6"},
		{"only the break added", "a: 1", "a: 1\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			plan := &CodifyPlan{Files: map[string]FileEdit{"vars.yml": {Old: []byte(c.old), New: []byte(c.new)}}}
			patch := Patch(plan)
			if (!strings.HasSuffix(c.old, "\n") || !strings.HasSuffix(c.new, "\n")) && !strings.Contains(patch, noNewline) &&
				strings.Count(c.old, "\n") < 4 {
				t.Errorf("no %q:\n%s", noNewline, patch)
			}
			for _, tool := range [][]string{{"git", "apply"}, {"patch", "-p1", "-i"}} {
				if _, err := exec.LookPath(tool[0]); err != nil {
					continue
				}
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "vars.yml"), []byte(c.old), 0o600); err != nil {
					t.Fatal(err)
				}
				pf := filepath.Join(t.TempDir(), "x.patch")
				if err := os.WriteFile(pf, []byte(patch), 0o600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(t.Context(), tool[0], append(tool[1:], pf)...) //nolint:gosec // the test's own tools
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s\n%s", tool[0], err, out, patch)
				}
				got, _ := os.ReadFile(filepath.Join(dir, "vars.yml")) //nolint:gosec // the test's own file
				if string(got) != c.new {
					t.Errorf("%s gave %q, want %q", tool[0], got, c.new)
				}
			}
		})
	}
}

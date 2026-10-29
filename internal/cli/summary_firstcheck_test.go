// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

// TestSummaryFirstPackageCheck: what a first full package check found is
// one line of its own, a block line for a target shown and a note for an
// unchanged one, never a change.
func TestSummaryFirstPackageCheck(t *testing.T) {
	f := &v1alpha1.FirstPackageCheck{
		Differ:  []string{"/usr/lib/systemd/system/nginx.service", "/usr/sbin/foo"},
		Missing: []string{"/var/lib/apt/lists/partial"},
	}
	const want = "first full package check: 2 package files differ from their package " +
		"(/usr/lib/systemd/system/nginx.service, /usr/sbin/foo); 1 missing (/var/lib/apt/lists/partial)"
	if got := v1alpha1.FirstPackageCheckText(f); got != want {
		t.Errorf("line = %q\nwant  %q", got, want)
	}
	many := &v1alpha1.FirstPackageCheck{Differ: []string{"/a", "/b", "/c", "/d", "/e", "/f", "/g"}}
	if got := v1alpha1.FirstPackageCheckText(many); !strings.HasSuffix(got, "(/a, /b, /c, /d, /e and 2 more)") {
		t.Errorf("capped line = %q", got)
	}
	if v1alpha1.FirstPackageCheckText(nil) != "" || v1alpha1.FirstPackageCheckText(&v1alpha1.FirstPackageCheck{}) != "" {
		t.Error("a line for nothing found")
	}

	one := &v1alpha1.FirstPackageCheck{Differ: []string{"/usr/sbin/foo"}}
	if got := v1alpha1.FirstPackageCheckText(one); got != "first full package check: 1 package file differs from its package (/usr/sbin/foo)" {
		t.Errorf("one file: %q", got)
	}

	// lemano diff names them in a section of their own, not as changes.
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	d := &v1alpha1.Diff{Target: "web1", From: 0, To: 1, Objects: v1alpha1.ObjectDiff{
		Added: []string{}, Removed: []string{}, Changed: []string{}, FirstPackageCheck: f,
	}}
	if err := printDiff(cmd, d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\nFirst package check (the starting point, not changes):\n  "+want+"\n") {
		t.Errorf("diff text:\n%s", out.String())
	}

	s := &v1alpha1.Summary{Headline: "1 server: 1 unchanged.", Until: time.Now(), Targets: []v1alpha1.TargetSummary{
		{Name: "web1", State: v1alpha1.SummaryUnchanged, FirstPackageCheck: f},
	}}
	var buf bytes.Buffer
	printSummary(&buf, s)
	if !strings.Contains(buf.String(), "notes:\n  web1: "+want+"\n") {
		t.Errorf("summary text:\n%s", buf.String())
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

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
	if got := firstCheckText(f); got != want {
		t.Errorf("line = %q\nwant  %q", got, want)
	}
	many := &v1alpha1.FirstPackageCheck{Differ: []string{"/a", "/b", "/c", "/d", "/e", "/f", "/g"}}
	if got := firstCheckText(many); !strings.HasSuffix(got, "(/a, /b, /c, /d, /e and 2 more)") {
		t.Errorf("capped line = %q", got)
	}
	if firstCheckText(nil) != "" || firstCheckText(&v1alpha1.FirstPackageCheck{}) != "" {
		t.Error("a line for nothing found")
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

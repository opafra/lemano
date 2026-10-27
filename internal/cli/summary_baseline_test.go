// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A target without a baseline does not need attention: one line names it,
// and --detailed-exitcode exits 0 for it.
func TestSummaryNoBaseline(t *testing.T) {
	s := &v1alpha1.Summary{FormatVersion: "1.0", Baseline: true,
		Headline: "3 servers since their baselines: 2 without a baseline, 1 unchanged.",
		Counts:   v1alpha1.SummaryCounts{Targets: 3, NoBaseline: 2, Unchanged: 1},
		Targets: []v1alpha1.TargetSummary{
			{Name: "app-01", State: v1alpha1.SummaryNoBaseline, Actions: []string{"lemano baseline app-01"}},
			{Name: "db-01", State: v1alpha1.SummaryUnchanged},
			{Name: "web-07", State: v1alpha1.SummaryNoBaseline, Actions: []string{"lemano baseline web-07"}},
		}}
	fc := &fakeClient{t: t, summary: func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) { return s, nil }}
	code, stdout, _ := run(t, fc, "summary", "--since", "baseline", "--detailed-exitcode")
	want := s.Headline + "\n\nno baseline: app-01, web-07 (lemano baseline NAME)\n"
	if code != ExitOK || stdout != want {
		t.Errorf("exit %d, text %q; want 0 and %q", code, stdout, want)
	}
}

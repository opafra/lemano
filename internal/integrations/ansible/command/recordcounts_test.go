// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"slices"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A pass after a run says how many changes it found, how many of those no
// changed task names, and, when the run could not be told from the rest of
// the period, that they were not attributed to it. Counts only.
func TestHostResultCounts(t *testing.T) {
	gen := int64(3)
	diff := &v1alpha1.ObjectDiff{Added: []string{"Package/nginx"}, Changed: []string{"File//etc/a", "Sysctl/vm.swappiness"}}
	tests := []struct {
		name          string
		attribution   *v1alpha1.AttributionCounts
		objects       *v1alpha1.ObjectDiff
		wantChanges   int
		wantUnmatched int
		wantNotAttr   bool
	}{
		{"two of three named by a task", &v1alpha1.AttributionCounts{Run: 3, Named: 2}, diff, 3, 1, false},
		{"all named", &v1alpha1.AttributionCounts{Run: 3, Named: 3}, diff, 3, 0, false},
		{"not attributed to the run", &v1alpha1.AttributionCounts{Unknown: 3}, diff, 3, 0, true},
		{"not a pass after a run", nil, diff, 3, 0, false},
		{"nothing changed", &v1alpha1.AttributionCounts{}, &v1alpha1.ObjectDiff{}, 0, 0, false},
	}
	t.Run("kinds left out of the run", func(t *testing.T) {
		r := hostResult("web1", v1alpha1.DiscoverResult{
			Target: "web1", Result: v1alpha1.PassChanged, Generation: &gen, Objects: diff,
			Attribution: &v1alpha1.AttributionCounts{Run: 2, Named: 2, Unknown: 1}, RunNotAttributedKinds: []string{"Sysctl"},
		})
		if !slices.Equal(r.NotAttributedKinds, []string{"Sysctl"}) || r.NotAttributed {
			t.Errorf("kinds %v, not attributed %v; want Sysctl and false", r.NotAttributedKinds, r.NotAttributed)
		}
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := hostResult("web1", v1alpha1.DiscoverResult{
				Target: "web1", Result: v1alpha1.PassChanged, Generation: &gen, Objects: tt.objects, Attribution: tt.attribution,
			})
			if r.Changes != tt.wantChanges || r.Unmatched != tt.wantUnmatched || r.NotAttributed != tt.wantNotAttr {
				t.Errorf("changes %d, unmatched %d, not attributed %v; want %d, %d, %v",
					r.Changes, r.Unmatched, r.NotAttributed, tt.wantChanges, tt.wantUnmatched, tt.wantNotAttr)
			}
		})
	}
}

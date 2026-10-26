// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/targets"
)

// A target stored before the interval existed has none: it must get the
// default, or every gap would open a blind window and every target would
// look overdue.
func TestStoredIntervalDefault(t *testing.T) {
	tests := []struct {
		name string
		spec *v1alpha1.DiscoverySpec
		want time.Duration
	}{
		{"no discovery settings", nil, targets.DefaultInterval},
		{"no interval", &v1alpha1.DiscoverySpec{}, targets.DefaultInterval},
		{"unparsable interval", &v1alpha1.DiscoverySpec{Interval: "soon"}, targets.DefaultInterval},
		{"interval set", &v1alpha1.DiscoverySpec{Interval: "30m0s"}, 30 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tg v1alpha1.Target
			tg.Spec.Discovery = tt.spec
			if got := storedInterval(tg); got != tt.want {
				t.Errorf("storedInterval = %v, want %v", got, tt.want)
			}
		})
	}
}

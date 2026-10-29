// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/store"
)

// TestSummaryFirstPackageCheckOnly: a host first read on an earlier day
// whose only generation in the period is the one its first full package
// check wrote is unchanged: what the check found is its starting point,
// carried apart, with no diff to look at. Another change in the period
// makes it changed as usual.
func TestSummaryFirstPackageCheckOnly(t *testing.T) {
	for _, c := range []struct {
		name    string
		also    map[string]string
		state   string
		changes int
	}{
		{"only the first check", nil, v1alpha1.SummaryUnchanged, 0},
		{"another object changed too", map[string]string{"File//etc/hosts": "2"}, v1alpha1.SummaryChanged, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newSumHarness(t)
			web := sumTargetOf(t, h, "web-01", time.Hour)
			web.gen(ago(30*time.Hour), map[string]string{"File//etc/hosts": "1"}, genOpts{})
			set := map[string]string{"File//usr/sbin/foo": "differs"}
			maps.Copy(set, c.also)
			seq := web.gen(ago(time.Hour), set, genOpts{firstCheck: []string{"File//usr/sbin/foo"}})
			if err := h.store.PutPackageFiles(t.Context(), store.PackageFiles{
				Target: "web-01", Table: []byte("x"), FullCheckAt: ago(time.Hour), FirstCheckSeq: &seq,
			}); err != nil {
				t.Fatal(err)
			}
			s := h.summary(t, SummaryInput{})
			got := targetOf(t, s, "web-01")
			if got.State != c.state || got.ObjectsChanged != c.changes {
				t.Errorf("state %s with %d objects changed, want %s with %d", got.State, got.ObjectsChanged, c.state, c.changes)
			}
			if got.FirstPackageCheck == nil || !slices.Equal(got.FirstPackageCheck.Differ, []string{"/usr/sbin/foo"}) {
				t.Errorf("first package check = %+v, want /usr/sbin/foo", got.FirstPackageCheck)
			}
			for _, g := range got.Groups {
				if slices.Contains(g.Objects, "File//usr/sbin/foo") {
					t.Errorf("the first check's finding is a change: %+v", g)
				}
			}
			hasDiff := slices.ContainsFunc(got.Actions, func(a string) bool { return strings.HasPrefix(a, "lemano diff") })
			if hasDiff != (c.state == v1alpha1.SummaryChanged) {
				t.Errorf("actions %v", got.Actions)
			}
			if c.state == v1alpha1.SummaryUnchanged && s.Counts.Changed != 0 {
				t.Errorf("counts %+v, want no changed target", s.Counts)
			}
		})
	}
}

// TestSummaryFirstDiscoveryWithFirstCheck: a target whose first pass, in
// the period, also ran the first full check is first discovered, a
// change, not a starting point to keep quiet.
func TestSummaryFirstDiscoveryWithFirstCheck(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web-01", time.Hour)
	seq := web.gen(ago(time.Hour), map[string]string{"File//usr/sbin/foo": "differs"},
		genOpts{firstCheck: []string{"File//usr/sbin/foo"}})
	if err := h.store.PutPackageFiles(t.Context(), store.PackageFiles{
		Target: "web-01", Table: []byte("x"), FullCheckAt: ago(time.Hour), FirstCheckSeq: &seq,
	}); err != nil {
		t.Fatal(err)
	}
	got := targetOf(t, h.summary(t, SummaryInput{}), "web-01")
	if !got.FirstDiscovery || got.State != v1alpha1.SummaryChanged {
		t.Errorf("first discovery %v, state %s; want a first discovery, changed", got.FirstDiscovery, got.State)
	}
}

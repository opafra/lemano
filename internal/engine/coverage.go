// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
)

// apiCoverage turns a pass's coverage into its API form, with the number
// of objects of each kind in objects (nil leaves the counts empty).
func apiCoverage(c *discovery.Coverage, objects map[string]canonical.Digest) *v1alpha1.Coverage {
	if c == nil {
		return nil
	}
	return &v1alpha1.Coverage{
		KindsRead:        slices.Clone(c.KindsRead),
		KindsFailed:      slices.Clone(c.KindsFailed),
		KindsSkipped:     slices.Clone(c.KindsSkipped),
		KindsUnsupported: slices.Clone(c.KindsUnsupported),
		Objects:          countObjects(objects),
	}
}

// generationCoverage is the coverage a generation records, or nil for a
// generation written before kinds were read.
func generationCoverage(g store.Generation) *v1alpha1.Coverage {
	o := g.Observation
	if o == nil || (len(o.KindsRead) == 0 && len(o.KindsFailed) == 0 && len(o.KindsSkipped) == 0 && len(o.KindsUnsupported) == 0) {
		return nil
	}
	return &v1alpha1.Coverage{
		KindsRead:        slices.Clone(o.KindsRead),
		KindsFailed:      slices.Clone(o.KindsFailed),
		KindsSkipped:     slices.Clone(o.KindsSkipped),
		KindsUnsupported: slices.Clone(o.KindsUnsupported),
		Objects:          countObjects(g.Objects),
	}
}

// apiPassErrors turns a pass's errors into their API form; nil for none.
func apiPassErrors(errs []store.PassError) []v1alpha1.PassError {
	if len(errs) == 0 {
		return nil
	}
	out := make([]v1alpha1.PassError, len(errs))
	for i, e := range errs {
		out[i] = v1alpha1.PassError{Kind: e.Kind, Scope: e.Scope, Message: e.Message, Expected: e.Expected}
	}
	return out
}

func countObjects(objects map[string]canonical.Digest) map[string]int {
	out := map[string]int{}
	for key := range objects {
		kind, _, _ := strings.Cut(key, "/")
		out[kind]++
	}
	return out
}

// apiVolatile gathers what a pass shows but never stores.
func apiVolatile(f discovery.Facts, objects map[string]map[string]any) *v1alpha1.Volatile {
	v := &v1alpha1.Volatile{Facts: map[string]any{}}
	if f.BootAppID != "" {
		v.Facts[discovery.FactBootAppID] = f.BootAppID
	}
	if f.UptimeSeconds != nil {
		v.Facts[discovery.FactUptimeSeconds] = *f.UptimeSeconds
	}
	if f.RebootRequired != nil {
		v.Facts[discovery.FactRebootRequired] = *f.RebootRequired
	}
	if f.Updates != nil {
		if f.Updates.Pending != nil {
			v.Facts[discovery.FactUpdatesPending] = *f.Updates.Pending
		}
		if f.Updates.Security != nil {
			v.Facts[discovery.FactUpdatesSecurity] = *f.Updates.Security
		}
		for count, reason := range f.Updates.Unavailable {
			v.Facts["updates.unavailable."+count] = reason
		}
	}
	if len(objects) > 0 {
		v.Objects = objects
	}
	return v
}

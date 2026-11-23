// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"maps"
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
		SourcesNotRead:   apiNotRead(o.NotRead),
		Objects:          countObjects(g.Objects),
	}
}

// kindStates maps each kind a pass did not read, because it needs root
// (skipped) or because the host cannot have it (unsupported), to that
// state. A kind that is not in the map was read or failed. It is nil when
// the coverage records nothing at all (a generation written before kinds
// were read), so that nothing can be said about any kind.
func kindStates(read, failed, skipped, unsupported []string) map[string]string {
	if len(read)+len(failed)+len(skipped)+len(unsupported) == 0 {
		return nil
	}
	states := map[string]string{}
	for _, k := range skipped {
		states[k] = v1alpha1.KindStateSkipped
	}
	for _, k := range unsupported {
		states[k] = v1alpha1.KindStateUnsupported
	}
	return states
}

// generationKindStates is the kindStates of a stored generation.
func generationKindStates(g store.Generation) map[string]string {
	o := g.Observation
	if o == nil {
		return nil
	}
	return kindStates(o.KindsRead, o.KindsFailed, o.KindsSkipped, o.KindsUnsupported)
}

// coverageKindStates is the kindStates of a pass's coverage.
func coverageKindStates(c *discovery.Coverage) map[string]string {
	if c == nil {
		return nil
	}
	return kindStates(c.KindsRead, c.KindsFailed, c.KindsSkipped, c.KindsUnsupported)
}

// diffKindStates lists the kinds that are skipped or unsupported in one of
// two generations and in another state in the other, sorted by kind. It
// lists nothing when either generation recorded no coverage.
func diffKindStates(a, b map[string]string) []v1alpha1.KindChange {
	if a == nil || b == nil {
		return nil
	}
	state := func(m map[string]string, kind string) string {
		if s, ok := m[kind]; ok {
			return s
		}
		return v1alpha1.KindStateRead
	}
	kinds := map[string]bool{}
	for k := range a {
		kinds[k] = true
	}
	for k := range b {
		kinds[k] = true
	}
	var out []v1alpha1.KindChange
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		if from, to := state(a, kind), state(b, kind); from != to {
			out = append(out, v1alpha1.KindChange{Kind: kind, From: from, To: to})
		}
	}
	return out
}

// diffObjectsByKind compares two object maps like diffObjects, but leaves
// out the objects of a kind that one side did not read because it needs
// root or because the host cannot have it: that side holds none, so they
// would show as removed or added though nothing changed on the host. The
// kinds concerned are returned instead. sa and sb are the kindStates of
// the two sides.
func diffObjectsByKind(a, b map[string]canonical.Digest, sa, sb map[string]string) (v1alpha1.ObjectDiff, []v1alpha1.KindChange) {
	d := diffObjects(a, b)
	kinds := diffKindStates(sa, sb)
	if len(kinds) == 0 {
		return d, nil
	}
	hidden := map[string]bool{}
	for _, k := range kinds {
		hidden[k.Kind] = true
	}
	keep := func(ids []string) []string {
		return slices.DeleteFunc(ids, func(id string) bool {
			kind, _, _ := strings.Cut(id, "/")
			return hidden[kind]
		})
	}
	d.Added, d.Removed, d.Changed = keep(d.Added), keep(d.Removed), keep(d.Changed)
	return d, kinds
}

// apiPassErrors turns a pass's errors into their API form; nil for none.
func apiPassErrors(errs []store.PassError) []v1alpha1.PassError {
	if len(errs) == 0 {
		return nil
	}
	out := make([]v1alpha1.PassError, len(errs))
	for i, e := range errs {
		out[i] = v1alpha1.PassError{Kind: e.Kind, Scope: e.Scope, Message: e.Message, Expected: e.Expected,
			Reason: cmp.Or(e.Reason, discovery.ReasonOf(e.Kind, e.Scope, e.Message)), Accepted: e.Accepted}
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
	if f.LoadAverage != nil {
		v.Facts[discovery.FactLoadAverage] = f.LoadAverage
	}
	if f.CPULimit != nil {
		v.Facts[discovery.FactCPULimit] = *f.CPULimit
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
	if f.FirstBoot != nil && f.FirstBoot.Time > 0 && f.FirstBoot.Source != "" {
		v.Facts[discovery.FactFirstBoot] = f.FirstBoot.Time
		v.Facts[discovery.FactFirstBootSource] = f.FirstBoot.Source
	}
	if c := f.Containers; c != nil {
		v.Facts[discovery.FactContainers] = map[string]any{"engine": c.Engine, "running": c.Running, "images": c.Images,
			"moreImages": c.MoreImages, "groups": c.Groups, "cluster": c.Cluster, "volumes": c.Volumes, "networks": c.Networks}
	}
	if len(objects) > 0 {
		v.Objects = objects
	}
	return v
}

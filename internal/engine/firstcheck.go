// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
)

// What a target's first full package check reveals is its starting point,
// not a change: a package file that already differed from its package
// before Lemano could check it, or that was already gone. The generation
// that check writes lists those objects (Observation.FirstPackageCheck),
// with the record it holds for each; comparisons across that generation
// list them apart (ObjectDiff.FirstPackageCheck) for as long as an object
// keeps that record, the way a kind read for the first time is not
// counted as added objects. A later change to one is a change.

// firstPackageFindings returns what this pass's first full check found:
// the File objects that say they differ from their package (or are gone)
// and that the latest generation did not already know as such. It
// returns nil when the pass is not the target's first full check.
func (p *pass) firstPackageFindings(ctx context.Context, doc *discovery.Document, latest *store.Generation, objects map[string]canonical.Digest) (*store.FirstPackageCheck, error) {
	pc := p.pkg
	if pc == nil || pc.mode != store.PackageCheckFull || !pc.prevFull.IsZero() || pc.off {
		return nil, nil
	}
	if doc.Coverage.Failed(discovery.ContentKind) {
		return nil, nil
	}
	for _, e := range doc.Errors {
		if e.Kind == discovery.ContentKind && e.Scope == "verify" {
			return nil, nil
		}
	}
	first := &store.FirstPackageCheck{}
	for _, o := range doc.Objects {
		if o.Kind != discovery.ContentKind {
			continue
		}
		if v, _ := o.Status[packageModifiedField].(bool); !v {
			continue
		}
		key := objectKey(o.Kind, o.ID)
		h, ok := objects[key]
		if !ok {
			continue
		}
		if latest != nil {
			known, err := p.e.knownModified(ctx, latest, key)
			if err != nil {
				return nil, err
			}
			if known {
				continue
			}
		}
		f := store.PackageFinding{Object: key, Record: h}
		if o.Status["type"] == "missing" {
			first.Missing = append(first.Missing, f)
		} else {
			first.Differ = append(first.Differ, f)
		}
	}
	if len(first.Differ)+len(first.Missing) == 0 {
		return nil, nil
	}
	byObject := func(a, b store.PackageFinding) int { return strings.Compare(a.Object, b.Object) }
	slices.SortFunc(first.Differ, byObject)
	slices.SortFunc(first.Missing, byObject)
	p.firstCheck = first
	return first, nil
}

// knownModified reports whether g already holds key as differing from its
// package.
func (e *Engine) knownModified(ctx context.Context, g *store.Generation, key string) (bool, error) {
	h, ok := g.Objects[key]
	if !ok {
		return false, nil
	}
	doc, err := e.store.Object(ctx, h)
	if err != nil {
		return false, err
	}
	var rec struct {
		Status map[string]any `json:"status"`
	}
	if err := json.Unmarshal(doc, &rec); err != nil {
		return false, fmt.Errorf("object %s: %w: %w", key, store.ErrCorrupt, err)
	}
	v, _ := rec.Status[packageModifiedField].(bool)
	return v, nil
}

// applyFirstCheck moves out of d the objects first found that objects
// (the later side of the comparison) still holds as found.
func applyFirstCheck(d *v1alpha1.ObjectDiff, first *store.FirstPackageCheck, objects map[string]canonical.Digest) {
	out := &v1alpha1.FirstPackageCheck{Differ: []string{}, Missing: []string{}}
	for _, list := range []struct {
		found []store.PackageFinding
		to    *[]string
	}{{first.Differ, &out.Differ}, {first.Missing, &out.Missing}} {
		for _, f := range list.found {
			if objects[f.Object] != f.Record {
				continue
			}
			if !slices.Contains(d.Added, f.Object) && !slices.Contains(d.Changed, f.Object) {
				continue
			}
			d.Added = slices.DeleteFunc(d.Added, func(s string) bool { return s == f.Object })
			d.Changed = slices.DeleteFunc(d.Changed, func(s string) bool { return s == f.Object })
			delete(d.Fields, f.Object)
			*list.to = append(*list.to, strings.TrimPrefix(f.Object, discovery.ContentKind+"/"))
		}
	}
	if len(out.Differ)+len(out.Missing) > 0 {
		d.FirstPackageCheck = out
	}
}

// firstCheckCount is how many files d lists as found by the first check.
func firstCheckCount(d v1alpha1.ObjectDiff) int {
	if d.FirstPackageCheck == nil {
		return 0
	}
	return len(d.FirstPackageCheck.Differ) + len(d.FirstPackageCheck.Missing)
}

// firstCheckBetween returns the findings of the target's first full
// package check when the generation it wrote is after a and up to b.
func (e *Engine) firstCheckBetween(ctx context.Context, a, b store.Generation) (*store.FirstPackageCheck, error) {
	pf, err := e.store.PackageFiles(ctx, b.Target)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	seq := pf.FirstCheckSeq
	if seq == nil || *seq <= a.Seq || *seq > b.Seq {
		return nil, nil
	}
	g := b
	if *seq != b.Seq {
		if g, err = e.store.Generation(ctx, b.Target, *seq); err != nil {
			return nil, err
		}
	}
	if g.Observation == nil {
		return nil, nil
	}
	return g.Observation.FirstPackageCheck, nil
}

// onlyFirstCheck reports whether the generations of a summary's period
// are only the one the target's first full package check wrote, and it
// changed nothing but what that check found.
func (e *Engine) onlyFirstCheck(ctx context.Context, name string, ts v1alpha1.TargetSummary) (bool, error) {
	// A first discovery in the period is news of its own, even when its
	// pass ran the first full check.
	if ts.FirstPackageCheck == nil || ts.FirstDiscovery || ts.ObjectsChanged+len(ts.Facts)+len(ts.Kinds) > 0 || len(ts.Generations) == 0 {
		return false, nil
	}
	pf, err := e.store.PackageFiles(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if pf.FirstCheckSeq == nil {
		return false, nil
	}
	for _, g := range ts.Generations {
		if g.Seq != *pf.FirstCheckSeq {
			return false, nil
		}
	}
	return true, nil
}

// firstCheckSummary says what a first full package check found, for the
// summary: the paths, the File kind's prefix left out.
func firstCheckSummary(first *store.FirstPackageCheck) *v1alpha1.FirstPackageCheck {
	out := &v1alpha1.FirstPackageCheck{Differ: []string{}, Missing: []string{}}
	for _, f := range first.Differ {
		out.Differ = append(out.Differ, strings.TrimPrefix(f.Object, discovery.ContentKind+"/"))
	}
	for _, f := range first.Missing {
		out.Missing = append(out.Missing, strings.TrimPrefix(f.Object, discovery.ContentKind+"/"))
	}
	return out
}

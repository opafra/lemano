// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/store"
)

// Baseline makes a generation the baseline of a target, the reference its
// later generations are compared with, or with req.Show only shows it.
// The baseline points to the generation; nothing is copied. A generation
// that already is the baseline is left as it is, unless objects were
// accepted into it from other generations: moving the baseline as a whole
// ends those. With req.Only or req.Skip, the objects they choose are
// taken into the baseline from the generation, and the baseline stays
// where it is.
func (e *Engine) Baseline(ctx context.Context, req v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error) {
	name := req.Name
	if req.Seq != nil && *req.Seq < 0 {
		return nil, invalidf("generation numbers start at 0")
	}
	if req.Show && req.Seq != nil {
		return nil, invalidf("give a generation to set the baseline, or show it, not both")
	}
	choosing := len(req.Only) > 0 || len(req.Skip) > 0
	if choosing && (req.Show || (len(req.Only) > 0 && len(req.Skip) > 0)) {
		return nil, invalidf("give objects to take into the baseline with --only or with --skip, not both, and not with --show")
	}
	if err := e.requireTarget(ctx, name); err != nil {
		return nil, err
	}
	resp := &v1alpha1.BaselineResponse{Target: name}
	if !req.Show {
		lk, err := e.locker.Acquire(ctx, name, "baseline")
		if err != nil {
			return nil, err
		}
		defer e.release(ctx, name, lk)
		if choosing {
			if resp.AcceptedNow, err = e.acceptObjects(ctx, name, req.Seq, req.Only, req.Skip); err != nil {
				return nil, err
			}
			resp.Set = len(resp.AcceptedNow) > 0
		} else if resp.Set, err = e.setBaseline(ctx, name, req.Seq); err != nil {
			return nil, err
		}
	}
	st, err := e.baselineStatus(ctx, name)
	if err != nil {
		return nil, err
	}
	resp.Baseline = st
	return resp, nil
}

// setBaseline makes generation seq, or the latest when seq is nil, the
// baseline of the target, and reports whether that changed anything.
func (e *Engine) setBaseline(ctx context.Context, name string, seq *int64) (bool, error) {
	var (
		g   store.Generation
		err error
	)
	if seq == nil {
		g, err = e.store.LatestGeneration(ctx, name)
	} else {
		g, err = e.store.Generation(ctx, name, *seq)
	}
	if errors.Is(err, store.ErrNotFound) {
		if seq == nil {
			return false, fmt.Errorf("target %s: %w: it has no generation", name, ErrNotFound)
		}
		return false, fmt.Errorf("target %s: %w: it has no generation %d", name, ErrNotFound, *seq)
	}
	if err != nil {
		return false, err
	}
	cur, err := e.store.Baseline(ctx, name)
	switch {
	case err == nil && cur.Seq == g.Seq && cur.Hash == g.Hash:
		accepted, err := e.store.BaselineObjects(ctx, name)
		if err != nil || len(accepted) == 0 {
			return false, err
		}
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return false, err
	}
	if _, err := e.store.SetBaseline(ctx, store.Baseline{Target: name, Seq: g.Seq, Hash: g.Hash, SetBy: e.actor}); err != nil {
		return false, err
	}
	e.log.Info("baseline set", "target", name, "generation", g.Seq)
	return true, nil
}

// acceptObjects takes into the baseline of a target the objects that
// differ between it and generation seq (the latest when nil) and that
// only or skip choose: each chosen object is accepted as it is in that
// generation, or as absent when the generation does not have it. The
// baseline's own generation and the history stay as they are. It returns
// the objects accepted. A name that matches no object that differs is
// refused, so that a mistyped name is not taken for an empty choice.
func (e *Engine) acceptObjects(ctx context.Context, name string, seq *int64, only, skip []string) ([]string, error) {
	_, base, err := e.baseline(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("target %s: %w: it has no baseline; accept a generation as its baseline first with: lemano baseline %s", name, ErrNotFound, name)
	}
	if err != nil {
		return nil, err
	}
	var g store.Generation
	if seq == nil {
		g, err = e.store.LatestGeneration(ctx, name)
	} else {
		g, err = e.store.Generation(ctx, name, *seq)
	}
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("target %s: %w: it has no such generation", name, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	d, _, err := e.diffGenerations(ctx, base, g)
	if err != nil {
		return nil, err
	}
	differ := slices.Concat(d.Added, d.Removed, d.Changed)
	names := only
	if len(skip) > 0 {
		names = skip
	}
	matched := map[string]bool{}
	for _, n := range names {
		found := false
		for _, id := range differ {
			if objectNamed(id, n) {
				matched[id] = true
				found = true
			}
		}
		if !found {
			return nil, invalidf("%q is not an object that differs between the baseline of %s and generation %d: name it as in lemano diff %s --baseline", n, name, g.Seq, name)
		}
	}
	var chosen []string
	for _, id := range differ {
		if matched[id] == (len(only) > 0) {
			chosen = append(chosen, id)
		}
	}
	slices.Sort(chosen)
	if len(chosen) == 0 {
		return nil, nil
	}
	rows := make([]store.BaselineObject, len(chosen))
	for i, id := range chosen {
		_, present := g.Objects[id]
		rows[i] = store.BaselineObject{Object: id, Seq: g.Seq, Present: present}
	}
	if err := e.store.AcceptBaselineObjects(ctx, name, rows); err != nil {
		return nil, err
	}
	e.log.Info("objects accepted into the baseline", "target", name, "generation", g.Seq, "objects", len(chosen))
	return chosen, nil
}

// objectNamed reports whether a name given on the command line names the
// object id: the object ("Kind/identity") or its identity alone.
func objectNamed(id, name string) bool {
	_, identity, _ := strings.Cut(id, "/")
	return id == name || identity == name
}

// baselineStatus returns a target's baseline and how its latest
// generation compares with it, or nil when it has no baseline.
func (e *Engine) baselineStatus(ctx context.Context, name string) (*v1alpha1.BaselineStatus, error) {
	ref, base, err := e.baseline(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	latest, err := e.store.LatestGeneration(ctx, name)
	if err != nil {
		return nil, err
	}
	st := &v1alpha1.BaselineStatus{BaselineRef: *ref, Generation: latest.Seq}
	states, err := e.baselineStates(ctx, base, latest)
	if err != nil {
		return nil, err
	}
	for _, s := range states {
		switch s {
		case v1alpha1.ObjectInSync:
			st.InSync++
		case v1alpha1.ObjectChanged:
			st.Changed++
		case v1alpha1.ObjectAdded:
			st.Added++
		case v1alpha1.ObjectMissing:
			st.Missing++
		}
	}
	return st, nil
}

// baseline reads a target's baseline and the generation it names, with
// the objects accepted from other generations put in place of their own
// state there: what later generations are compared with. The error wraps
// store.ErrNotFound when the target has none.
func (e *Engine) baseline(ctx context.Context, name string) (*v1alpha1.BaselineRef, store.Generation, error) {
	b, err := e.store.Baseline(ctx, name)
	if err != nil {
		return nil, store.Generation{}, err
	}
	g, err := e.store.Generation(ctx, name, b.Seq)
	if err != nil {
		return nil, store.Generation{}, err
	}
	if g.Hash != b.Hash {
		return nil, store.Generation{}, fmt.Errorf("baseline of %s: %w: generation %d has another hash", name, store.ErrCorrupt, b.Seq)
	}
	ref := &v1alpha1.BaselineRef{Seq: b.Seq, TargetUID: g.TargetUID, Hash: b.Hash.String(), SetAt: b.SetAt, SetBy: b.SetBy}
	accepted, err := e.store.BaselineObjects(ctx, name)
	if err != nil {
		return nil, store.Generation{}, err
	}
	if len(accepted) == 0 {
		return ref, g, nil
	}
	g.Objects = maps.Clone(g.Objects)
	from := map[int64]store.Generation{}
	for _, a := range accepted {
		ref.Accepted = append(ref.Accepted, v1alpha1.AcceptedObject{ID: a.Object, Generation: a.Seq, Absent: !a.Present})
		if !a.Present {
			delete(g.Objects, a.Object)
			continue
		}
		src, ok := from[a.Seq]
		if !ok {
			if src, err = e.store.Generation(ctx, name, a.Seq); err != nil {
				return nil, store.Generation{}, err
			}
			from[a.Seq] = src
		}
		h, ok := src.Objects[a.Object]
		if !ok {
			return nil, store.Generation{}, fmt.Errorf("baseline of %s: %w: %s was accepted from generation %d, which does not have it", name, store.ErrCorrupt, a.Object, a.Seq)
		}
		g.Objects[a.Object] = h
	}
	return ref, g, nil
}

// DiffBaseline compares a target's baseline with generation to, or with
// the latest generation when to is negative: a diff from the baseline,
// with the state of each object.
func (e *Engine) DiffBaseline(ctx context.Context, name string, to int64, opts DiffOptions) (*v1alpha1.Diff, error) {
	if err := e.requireTarget(ctx, name); err != nil {
		return nil, err
	}
	ref, base, err := e.baseline(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("target %s: %w: it has no baseline; accept a generation as its baseline with: lemano baseline %s", name, ErrNotFound, name)
	}
	if err != nil {
		return nil, err
	}
	if to < 0 {
		latest, err := e.store.LatestGeneration(ctx, name)
		if err != nil {
			return nil, err
		}
		to = latest.Seq
	}
	g, err := e.store.Generation(ctx, name, to)
	if err != nil {
		return nil, err
	}
	d, err := e.diffLoaded(ctx, name, base, g, opts)
	if err != nil {
		return nil, err
	}
	d.Baseline = ref
	d.States = objectStates(base, g, d.Objects, d.Kinds)
	return d, nil
}

// baselineStates gives the state of each object of a generation g and of
// its baseline base, by identity: in sync (the same content in both),
// changed, added (only in g) or missing (only in the baseline). The
// objects of a kind that one of the two did not read, because it needs
// root or the host cannot have it, get no state: those kinds are returned
// instead, as a diff names them.
func (e *Engine) baselineStates(ctx context.Context, base, g store.Generation) (map[string]string, error) {
	d, kinds, err := e.diffGenerations(ctx, base, g)
	if err != nil {
		return nil, err
	}
	return objectStates(base, g, d, kinds), nil
}

// objectStates is baselineStates from the diff of the two generations.
// An object that only a new version of its kind wrote again is in sync:
// its content is the baseline's.
func objectStates(base, g store.Generation, d v1alpha1.ObjectDiff, kinds []v1alpha1.KindChange) map[string]string {
	hidden := map[string]bool{}
	for _, k := range kinds {
		hidden[k.Kind] = true
	}
	changed := map[string]bool{}
	for _, key := range d.Changed {
		changed[key] = true
	}
	states := map[string]string{}
	for key := range g.Objects {
		kind, _, _ := strings.Cut(key, "/")
		if _, ok := base.Objects[key]; ok && !changed[key] && !hidden[kind] {
			states[key] = v1alpha1.ObjectInSync
		}
	}
	for _, key := range d.Changed {
		states[key] = v1alpha1.ObjectChanged
	}
	for _, key := range d.Added {
		states[key] = v1alpha1.ObjectAdded
	}
	for _, key := range d.Removed {
		states[key] = v1alpha1.ObjectMissing
	}
	return states
}

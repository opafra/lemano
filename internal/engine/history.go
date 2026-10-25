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
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
)

// requireTarget fails with ErrNotFound when the store has no such target.
func (e *Engine) requireTarget(ctx context.Context, name string) error {
	_, err := e.store.Target(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("target %s: %w: it has not been discovered", name, ErrNotFound)
	}
	return err
}

// History returns a target's generations, and with withPasses its passes
// and blind windows.
func (e *Engine) History(ctx context.Context, name string, withPasses bool) (*v1alpha1.History, error) {
	if err := e.requireTarget(ctx, name); err != nil {
		return nil, err
	}
	sums, err := e.store.History(ctx, name)
	if err != nil {
		return nil, err
	}
	h := &v1alpha1.History{Target: name, Generations: []v1alpha1.GenerationSummary{}}
	var (
		prev     discovery.Facts
		prevUID  string
		prevObjs map[string]canonical.Digest
	)
	for _, s := range sums {
		g, err := e.store.Generation(ctx, name, s.Seq)
		if err != nil {
			return nil, err
		}
		facts, err := generationFacts(g)
		if err != nil {
			return nil, err
		}
		gs := v1alpha1.GenerationSummary{
			Seq: s.Seq, TargetUID: g.TargetUID, Hash: s.Hash.String(), CreatedAt: s.CreatedAt,
			Trigger: string(s.Trigger), Status: string(s.Status), PassID: s.PassID,
			Changed: []string{},
		}
		if s.Seq == 0 {
			gs.Summary = "first discovery"
		} else {
			changes, err := diffFacts(prev, facts)
			if err != nil {
				return nil, err
			}
			gs.Changed = changedNames(changes)
			gs.Summary = summarise(gs.Changed, diffObjects(prevObjs, g.Objects), prevUID != g.TargetUID, g.TargetUID)
		}
		h.Generations = append(h.Generations, gs)
		prev, prevUID, prevObjs = facts, g.TargetUID, g.Objects
	}
	if !withPasses {
		return h, nil
	}
	passes, err := e.store.Passes(ctx, name, time.Time{})
	if err != nil {
		return nil, err
	}
	h.Passes = []v1alpha1.Pass{}
	for _, p := range passes {
		ap := v1alpha1.Pass{
			ID: p.ID, Run: p.Run, StartedAt: p.StartedAt, DurationMs: p.Duration.Milliseconds(),
			Result: v1alpha1.PassResult(p.Result), Rebooted: p.Rebooted, Privilege: string(p.Privilege),
			Generation: p.Generation, KindsFailed: slices.Clone(p.KindsFailed), Errors: []v1alpha1.PassError{},
		}
		for _, pe := range p.Errors {
			ap.Errors = append(ap.Errors, v1alpha1.PassError{Kind: pe.Kind, Scope: pe.Scope, Message: pe.Message})
		}
		h.Passes = append(h.Passes, ap)
	}
	h.BlindWindows = blindWindows(passes)
	return h, nil
}

// summarise says in a few words which facts changed, how many objects
// were added, removed and changed, and whether the generation starts a
// new life of the target (its targetUid differs from the previous
// generation's).
func summarise(changed []string, objs v1alpha1.ObjectDiff, newLife bool, uid string) string {
	s := "no fact changed"
	if len(changed) > 0 {
		s = "changed: " + strings.Join(changed, ", ")
	}
	if n := len(objs.Added) + len(objs.Removed) + len(objs.Changed); n > 0 {
		s += fmt.Sprintf("; objects: %d added, %d removed, %d changed", len(objs.Added), len(objs.Removed), len(objs.Changed))
	}
	if newLife {
		s = "new machine identity, targetUid " + uid + "; " + s
	}
	return s
}

// blindWindows returns the periods in which the target was not seen: each
// run of unreachable passes, from the end of the last pass that reached
// the target to the start of the next one that reached it, or open while
// none has. Unreachable passes before the first pass that reached the
// target open no window: the target was not observed yet, which is not the
// same as losing sight of it. Passes are in the order they started.
//
// Windows from a missed cadence need a configured cadence, which does not
// exist yet; only unreachable passes open a window.
func blindWindows(passes []store.Pass) []v1alpha1.BlindWindow {
	out := []v1alpha1.BlindWindow{}
	var (
		seen     bool
		lastSeen time.Time
		open     *v1alpha1.BlindWindow
	)
	for _, p := range passes {
		if p.Result == store.PassUnreachable {
			if !seen {
				// Not yet observed, not blind: a window lies between two
				// passes that reached the target. The passes stay listed.
				continue
			}
			if open == nil {
				open = &v1alpha1.BlindWindow{From: lastSeen}
			}
			open.UnreachablePasses++
			continue
		}
		if open != nil {
			to := p.StartedAt
			open.To = &to
			out = append(out, *open)
			open = nil
		}
		seen = true
		lastSeen = p.StartedAt.Add(p.Duration)
	}
	if open != nil {
		out = append(out, *open)
	}
	return out
}

// Diff compares generations from and to of a target: the facts that
// differ and the object maps.
func (e *Engine) Diff(ctx context.Context, name string, from, to int64) (*v1alpha1.Diff, error) {
	if from < 0 || to < 0 {
		return nil, invalidf("generation numbers start at 0")
	}
	if err := e.requireTarget(ctx, name); err != nil {
		return nil, err
	}
	a, err := e.store.Generation(ctx, name, from)
	if err != nil {
		return nil, err
	}
	b, err := e.store.Generation(ctx, name, to)
	if err != nil {
		return nil, err
	}
	fa, err := generationFacts(a)
	if err != nil {
		return nil, err
	}
	fb, err := generationFacts(b)
	if err != nil {
		return nil, err
	}
	facts, err := diffFacts(fa, fb)
	if err != nil {
		return nil, err
	}
	return &v1alpha1.Diff{
		Target: name, From: from, To: to,
		FromTargetUID: a.TargetUID, ToTargetUID: b.TargetUID,
		Facts: facts, Objects: diffObjects(a.Objects, b.Objects),
	}, nil
}

// diffObjects compares two object maps: identities only in b are added,
// only in a removed, and in both with different hashes changed.
func diffObjects[V comparable](a, b map[string]V) v1alpha1.ObjectDiff {
	d := v1alpha1.ObjectDiff{Added: []string{}, Removed: []string{}, Changed: []string{}}
	for _, id := range slices.Sorted(maps.Keys(b)) {
		va, ok := a[id]
		switch {
		case !ok:
			d.Added = append(d.Added, id)
		case va != b[id]:
			d.Changed = append(d.Changed, id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(a)) {
		if _, ok := b[id]; !ok {
			d.Removed = append(d.Removed, id)
		}
	}
	return d
}

// Verify walks a target's hash chain from generation 0.
func (e *Engine) Verify(ctx context.Context, name string) (*v1alpha1.VerifyResult, error) {
	if err := e.requireTarget(ctx, name); err != nil {
		return nil, err
	}
	r, err := e.store.Verify(ctx, name)
	if err != nil {
		return nil, err
	}
	out := &v1alpha1.VerifyResult{Target: name, OK: r.OK(), Generations: r.Generations, Objects: r.Objects, Blobs: r.Blobs}
	if r.Break != nil {
		out.Break = &v1alpha1.ChainBreak{Seq: r.Break.Seq, Kind: string(r.Break.Kind), Detail: r.Break.Detail}
		e.log.Warn("chain broken", "target", name, "generation", r.Break.Seq, "kind", r.Break.Kind)
	}
	return out, nil
}

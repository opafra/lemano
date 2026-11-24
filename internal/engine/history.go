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
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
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
	st, err := e.store.Target(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("target %s: %w: it has not been discovered", name, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	spec, err := storedSpec(st)
	if err != nil {
		return nil, err
	}
	sums, err := e.store.History(ctx, name)
	if err != nil {
		return nil, err
	}
	h := &v1alpha1.History{Target: name, Generations: []v1alpha1.GenerationSummary{}}
	var prev *store.Generation
	for _, s := range sums {
		g, err := e.store.Generation(ctx, name, s.Seq)
		if err != nil {
			return nil, err
		}
		gs, err := e.generationSummary(ctx, prev, g, s)
		if err != nil {
			return nil, err
		}
		h.Generations = append(h.Generations, gs)
		prev = &g
	}
	passes, err := e.store.Passes(ctx, name, time.Time{})
	if err != nil {
		return nil, err
	}
	h.Runs = runPasses(passes, h.Generations)
	if !withPasses {
		return h, nil
	}
	h.Passes = []v1alpha1.Pass{}
	for _, p := range passes {
		ap := v1alpha1.Pass{
			ID: p.ID, Run: p.Run, StartedAt: p.StartedAt, DurationMs: p.Duration.Milliseconds(),
			Result: v1alpha1.PassResult(p.Result), Rebooted: p.Rebooted, Privilege: string(p.Privilege),
			Generation: p.Generation, PackageCheck: string(p.PackageCheck),
			KindsFailed: slices.Clone(p.KindsFailed), Errors: []v1alpha1.PassError{},
		}
		if errs := apiPassErrors(p.Errors); errs != nil {
			ap.Errors = errs
		}
		if len(p.StepTimes) > 0 {
			ap.StepMs = make(map[string]int64, len(p.StepTimes))
			for k, d := range p.StepTimes {
				ap.StepMs[k] = d.Milliseconds()
			}
		}
		h.Passes = append(h.Passes, ap)
	}
	interval := storedInterval(spec)
	h.Interval = interval.String()
	h.BlindWindows = blindWindows(passes, interval, e.now())
	switch pf, err := e.store.PackageFiles(ctx, name); {
	case err == nil && !pf.FullCheckAt.IsZero():
		at := pf.FullCheckAt
		h.LastFullPackageCheck = &at
	case err != nil && !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	return h, nil
}

// generationSummary returns the history line of generation g, whose
// summary columns are s, compared with prev, the generation before it;
// prev is nil for generation 0.
func (e *Engine) generationSummary(ctx context.Context, prev *store.Generation, g store.Generation, s store.GenerationSummary) (v1alpha1.GenerationSummary, error) {
	gs := v1alpha1.GenerationSummary{
		Seq: s.Seq, TargetUID: g.TargetUID, Hash: s.Hash.String(), CreatedAt: s.CreatedAt,
		Trigger: string(s.Trigger), Status: string(s.Status), PassID: s.PassID,
		Changed: []string{},
	}
	facts, err := generationFacts(g)
	if err != nil {
		return gs, err
	}
	kindState := generationKindStates(g)
	var prevNotRead []store.NotRead
	if prev == nil {
		gs.Summary = "first discovery"
		if note := kindsNote(firstKindChanges(kindState)); note != "" {
			gs.Summary += "; " + note
		}
	} else {
		prevFacts, err := generationFacts(*prev)
		if err != nil {
			return gs, err
		}
		changes, err := diffFacts(prevFacts, facts)
		if err != nil {
			return gs, err
		}
		gs.Changed = changedNames(changes)
		objs, kinds, err := e.diffObjectMaps(ctx, prev.Objects, g.Objects, generationKindStates(*prev), kindState)
		if err != nil {
			return gs, err
		}
		if g.Observation != nil && g.Observation.FirstPackageCheck != nil {
			applyFirstCheck(&objs, g.Observation.FirstPackageCheck, g.Objects)
		}
		gs.Summary = summarise(gs.Changed, objs, prev.TargetUID != g.TargetUID, g.TargetUID)
		if g.Trigger.Type == store.TriggerRun {
			gs.Summary = runChanges(gs.Changed, objs)
		}
		if note := kindsNote(kinds); note != "" {
			gs.Summary += "; " + note
		}
		if note := v1alpha1.FirstPackageCheckText(objs.FirstPackageCheck); note != "" {
			gs.Summary += "; " + note
		}
		prevNotRead = latestNotRead(prev)
	}
	if note := notReadNote(prevNotRead, latestNotRead(&g)); note != "" {
		gs.Summary += "; " + note
	}
	if gs.Attribution, err = attributionCounts(g); err != nil {
		return gs, err
	}
	if g.Trigger.Type == store.TriggerRun {
		gs.Run = runRef(g.Trigger.Outside)
		gs.Summary = runSummary(g) + ": " + gs.Summary + runAttributionNote(gs.Attribution, g.Trigger.Outside)
	} else {
		gs.Summary += attributionNote(gs.Attribution)
	}
	if g.Trigger.Type == store.TriggerRevert || g.Trigger.Type == store.TriggerTrial {
		// What a revert or a trial did is the point of its generation;
		// its objects are those it was planned against.
		revertSummary(&gs, g)
	}
	return gs, nil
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
	if note := kindUpdatesNote(objs.KindUpdated); note != "" {
		s += "; " + note
	}
	if newLife {
		s = "new machine identity, targetUid " + uid + "; " + s
	}
	return s
}

// firstKindChanges lists, for a first generation, the kinds it did not
// read because they need root or because the host cannot have them, as
// changes from nothing.
func firstKindChanges(states map[string]string) []v1alpha1.KindChange {
	var out []v1alpha1.KindChange
	for _, kind := range slices.Sorted(maps.Keys(states)) {
		out = append(out, v1alpha1.KindChange{Kind: kind, To: states[kind]})
	}
	return out
}

// kindsNote says in a few words which kinds a generation did not read or
// began to read again, or "" when there are none: "Sysctl now skipped
// (needs root)", "Package not supported on this host".
func kindsNote(changes []v1alpha1.KindChange) string {
	var parts []string
	for _, c := range changes {
		switch {
		case c.To == v1alpha1.KindStateRead:
			parts = append(parts, c.Kind+" now read")
		case c.From == "":
			parts = append(parts, c.Kind+" "+v1alpha1.KindStateText(c.To))
		default:
			parts = append(parts, c.Kind+" now "+v1alpha1.KindStateText(c.To))
		}
	}
	return strings.Join(parts, ", ")
}

// blindWindowIntervals is how many intervals without a successful pass it
// takes for a blind window to open. One missed pass is not a loss of
// sight: a timer fires late, a pass runs long, a host reboots. Two in a
// row is.
const blindWindowIntervals = 2

// maxOverdueSlack bounds overdueSlack.
const maxOverdueSlack = 10 * time.Minute

// overdueSlack is how late a pass may start, past one interval after the
// latest pass started, before it is overdue: a scheduler that delays each
// run by a random time (a systemd timer's RandomizedDelaySec) and the time
// a pass takes to be recorded make the gap between two passes longer than
// the interval on a healthy schedule. Half the interval, at most ten
// minutes.
func overdueSlack(interval time.Duration) time.Duration {
	return min(interval/2, maxOverdueSlack)
}

// storedInterval returns the interval of a stored target: the one its
// file declared at the last discover, or the default for a copy stored
// before intervals existed.
func storedInterval(t v1alpha1.Target) time.Duration {
	if d := t.Spec.Discovery; d != nil && d.Interval != "" {
		if v, err := time.ParseDuration(d.Interval); err == nil && v > 0 {
			return v
		}
	}
	return targets.DefaultInterval
}

// blindWindows returns the periods in which the target was not seen: from
// the end of the last pass that reached it to the start of the next one
// that reached it, when that is more than two intervals later, or open
// while the last pass that reached it ended more than two intervals before
// now. Unreachable passes do not open a window by themselves; each window
// counts those it holds. Nothing is blind before the first pass that
// reached the target: it was not observed yet, which is not the same as
// losing sight of it. Passes are in the order they started.
func blindWindows(passes []store.Pass, interval time.Duration, now time.Time) []v1alpha1.BlindWindow {
	out := []v1alpha1.BlindWindow{}
	limit := blindWindowIntervals * interval
	var (
		seen        bool
		lastSeen    time.Time
		unreachable int
	)
	for _, p := range passes {
		if p.Result == store.PassUnreachable {
			if seen {
				unreachable++
			}
			continue
		}
		if neverConnected(p) {
			// Interrupted before the host answered: recorded as partial,
			// it did not see the host either.
			continue
		}
		if seen && p.StartedAt.Sub(lastSeen) > limit {
			to := p.StartedAt
			out = append(out, v1alpha1.BlindWindow{From: lastSeen, To: &to, UnreachablePasses: unreachable})
		}
		seen = true
		unreachable = 0
		lastSeen = p.StartedAt.Add(p.Duration)
	}
	if seen && now.Sub(lastSeen) > limit {
		out = append(out, v1alpha1.BlindWindow{From: lastSeen, UnreachablePasses: unreachable})
	}
	return out
}

// neverConnected reports whether a pass stopped at the connection, before
// the host answered: its error names the connector's connect step.
func neverConnected(p store.Pass) bool {
	for _, e := range p.Errors {
		if e.Kind == "connector" && e.Scope == "connect" {
			return true
		}
	}
	return false
}

// DiffOptions say what a diff carries beyond the fields of each changed
// object.
type DiffOptions struct {
	// Content says which changes of file content the diff spells out;
	// ContentNone (the zero value) gives none.
	Content v1alpha1.ContentMode
}

// Diff compares generations from and to of a target: the facts that
// differ, the object maps, and the fields of each changed object, and the
// content of the changed files when opts asks for it.
func (e *Engine) Diff(ctx context.Context, name string, from, to int64, opts DiffOptions) (*v1alpha1.Diff, error) {
	if from < 0 || to < 0 {
		return nil, invalidf("generation numbers start at 0")
	}
	if !opts.Content.Valid() {
		return nil, invalidf("content mode %q is not one of: safe, all", opts.Content)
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
	return e.diffLoaded(ctx, name, a, b, opts)
}

// diffLoaded is Diff of two generations already read, which need not be
// stored as they are: a baseline with objects accepted from later
// generations is compared as one.
func (e *Engine) diffLoaded(ctx context.Context, name string, a, b store.Generation, opts DiffOptions) (*v1alpha1.Diff, error) {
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
	objs, kinds, err := e.diffGenerations(ctx, a, b)
	if err != nil {
		return nil, err
	}
	if err := e.fieldsOf(ctx, &objs, a.Objects, b.Objects); err != nil {
		return nil, err
	}
	if opts.Content != v1alpha1.ContentNone {
		if err := e.contentChanges(ctx, name, opts.Content, &objs, a.Objects, b.Objects); err != nil {
			return nil, err
		}
	}
	attrs, err := e.diffAttributions(ctx, name, a.Seq, b.Seq, objs)
	if err != nil {
		return nil, err
	}
	return &v1alpha1.Diff{
		Target: name, From: a.Seq, To: b.Seq,
		FromTargetUID: a.TargetUID, ToTargetUID: b.TargetUID,
		Facts: facts, Objects: objs, Kinds: kinds, Attribution: attrs,
		NotRead: apiNotRead(latestNotRead(&b)),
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

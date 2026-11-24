// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

// groupObjects is how many identities a change group lists; the others
// are counted.
const groupObjects = 10

// summaryWorkers bounds the targets a summary reads at once: as many as
// the store lets read together.
const summaryWorkers = 8

// SummaryInput is a request for a summary, with the selector parsed.
type SummaryInput struct {
	Names    []string
	Selector targets.Selector
	// Since is a Go duration, v1alpha1.SinceBaseline, or empty for
	// v1alpha1.DefaultSummaryPeriod.
	Since string
}

// Summary says what changed on targets in a period, who did it, and what
// needs attention, from the store alone: it connects to no server. The
// period ends now and starts in.Since ago, or at each target's baseline.
func (e *Engine) Summary(ctx context.Context, in SummaryInput) (*v1alpha1.Summary, error) {
	now := e.now().UTC()
	out := &v1alpha1.Summary{FormatVersion: v1alpha1.SummaryFormatVersion, Until: now, Targets: []v1alpha1.TargetSummary{}}
	var since time.Time
	switch in.Since {
	case v1alpha1.SinceBaseline:
		out.Baseline = true
	case "":
		since = now.Add(-v1alpha1.DefaultSummaryPeriod)
	default:
		d, err := time.ParseDuration(in.Since)
		if err != nil || d <= 0 {
			return nil, invalidf("invalid period %q: want a positive Go duration such as 24h or 168h, or %s", in.Since, v1alpha1.SinceBaseline)
		}
		since = now.Add(-d)
	}
	if !out.Baseline {
		out.Since = &since
	}
	if len(in.Names) > 0 && !in.Selector.Empty() {
		return nil, invalidf("give target names or a selector, not both")
	}
	stored, err := e.summaryTargets(ctx, in.Names)
	if err != nil {
		return nil, err
	}
	// Reading a generation checks its form and its hash, which dominates
	// the time a summary takes: targets are summarised side by side, by
	// a bounded pool of workers that each take the next target.
	type result struct {
		ts   v1alpha1.TargetSummary
		keep bool
		err  error
	}
	results := make([]result, len(stored))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(summaryWorkers, runtime.GOMAXPROCS(0), len(stored)) {
		wg.Go(func() {
			for i := range jobs {
				r := &results[i]
				t, err := e.targetWithStatus(ctx, stored[i])
				if err != nil {
					r.err = err
					continue
				}
				if !in.Selector.Matches(targets.MergeLabels(t.Metadata.Labels, t.Status.DerivedLabels)) {
					continue
				}
				r.ts, r.err = e.targetSummary(ctx, t, now, since, out.Baseline)
				r.keep = r.err == nil
			}
		})
	}
	for i := range stored {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	for _, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		if r.keep {
			out.Targets = append(out.Targets, r.ts)
		}
	}
	for _, ts := range out.Targets {
		out.Counts.Targets++
		switch ts.State {
		case v1alpha1.SummaryAttention:
			out.Counts.Attention++
		case v1alpha1.SummaryNotRead:
			out.Counts.NotRead++
		case v1alpha1.SummaryNoBaseline:
			out.Counts.NoBaseline++
		case v1alpha1.SummaryChanged:
			out.Counts.Changed++
		default:
			out.Counts.Unchanged++
		}
	}
	out.Headline = headline(out, now.In(e.loc))
	return out, nil
}

// summaryTargets returns the stored targets named, by name, or every
// stored target when none is named.
func (e *Engine) summaryTargets(ctx context.Context, names []string) ([]store.Target, error) {
	if len(names) == 0 {
		return e.store.Targets(ctx)
	}
	var out []store.Target
	for _, name := range slices.Compact(slices.Sorted(slices.Values(names))) {
		st, err := e.store.Target(ctx, name)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("target %s: %w: it has not been discovered", name, ErrNotFound)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// targetSummary summarises one target, whose status t carries: since
// is the start of the period, unless withBaseline asks for the changes
// since the target's baseline.
func (e *Engine) targetSummary(ctx context.Context, t v1alpha1.Target, now, since time.Time, withBaseline bool) (v1alpha1.TargetSummary, error) {
	name := t.Metadata.Name
	status := t.Status
	ts := v1alpha1.TargetSummary{Name: name}
	for _, c := range status.Conditions {
		if c.Status == "True" {
			ts.Conditions = append(ts.Conditions, c)
		}
	}
	if b := status.Baseline; b != nil {
		n := b.Changed + b.Added + b.Missing
		ts.ObjectsChangedSinceBaseline = &n
	}
	if c := status.Coverage; c != nil {
		ts.KindsNotRead = len(c.KindsFailed) + len(c.KindsSkipped) + len(c.KindsUnsupported)
	}
	if err := e.summaryPasses(ctx, &ts, t, now, since); err != nil {
		return ts, err
	}
	sums, err := e.store.History(ctx, name)
	if err != nil {
		return ts, err
	}
	noBaseline := false
	if len(sums) > 0 {
		from, inPeriod, ok, err := e.summaryPeriod(ctx, name, sums, since, withBaseline)
		if err != nil {
			return ts, err
		}
		if ok {
			var base *store.Generation
			if withBaseline {
				// With objects accepted into it, the baseline is not its
				// generation alone.
				_, g, err := e.baseline(ctx, name)
				if err != nil {
					return ts, err
				}
				base = &g
			}
			if err := e.summaryChanges(ctx, &ts, name, sums, from, inPeriod, base); err != nil {
				return ts, err
			}
			if withBaseline {
				b := from
				ts.Baseline = &b
			}
		} else {
			noBaseline = true
		}
	}
	changed := len(ts.Generations) > 0
	if changed {
		// A generation that holds only what the first full package check
		// found is the target's starting point, not a change.
		only, err := e.onlyFirstCheck(ctx, name, ts)
		if err != nil {
			return ts, err
		}
		changed = !only
	}
	if withBaseline {
		changed = ts.ObjectsChanged+len(ts.Facts)+len(ts.Kinds) > 0
	}
	failedRun := slices.ContainsFunc(ts.Generations, func(g v1alpha1.SummaryGeneration) bool {
		return g.Run != nil && runFailed(g.Run.Outcome)
	}) || slices.ContainsFunc(ts.Runs, func(r v1alpha1.RunPass) bool { return runFailed(r.Outcome) })
	switch {
	case len(ts.Conditions) > 0:
		ts.State = v1alpha1.SummaryAttention
	case failedRun:
		// A run that failed on the host is attention, as a condition is:
		// its changes may be half done.
		ts.State = v1alpha1.SummaryAttention
	case len(ts.NotRead) > 0:
		ts.State = v1alpha1.SummaryNotRead
	case noBaseline:
		ts.State = v1alpha1.SummaryNoBaseline
	case changed:
		ts.State = v1alpha1.SummaryChanged
	default:
		ts.State = v1alpha1.SummaryUnchanged
	}
	ts.Actions = summaryActions(ts, withBaseline, noBaseline, changed)
	return ts, nil
}

// summaryPeriod finds where a target's changes are counted from: the
// latest generation written at or before since, or the baseline. It
// returns that generation's number and the generations after it, in the
// period. ok is false when the summary is since the baseline and the
// target has none. A target whose first generation was written in the
// period counts from generation 0, which is then in the period too.
func (e *Engine) summaryPeriod(ctx context.Context, name string, sums []store.GenerationSummary, since time.Time, withBaseline bool) (int64, []store.GenerationSummary, bool, error) {
	if withBaseline {
		b, err := e.store.Baseline(ctx, name)
		if errors.Is(err, store.ErrNotFound) {
			return 0, nil, false, nil
		}
		if err != nil {
			return 0, nil, false, err
		}
		var after []store.GenerationSummary
		for _, s := range sums {
			if s.Seq > b.Seq {
				after = append(after, s)
			}
		}
		return b.Seq, after, true, nil
	}
	first := len(sums)
	for i, s := range sums {
		if s.CreatedAt.After(since) {
			first = i
			break
		}
	}
	if first == 0 {
		return 0, sums, true, nil
	}
	return sums[first-1].Seq, sums[first:], true, nil
}

// summaryChanges fills what changed on a target between generation from
// and its latest one: the generations of the period, the facts, the
// objects grouped by cause, and the kinds whose coverage changed.
func (e *Engine) summaryChanges(ctx context.Context, ts *v1alpha1.TargetSummary, name string, sums []store.GenerationSummary, from int64, inPeriod []store.GenerationSummary, accepted *store.Generation) error {
	to := sums[len(sums)-1].Seq
	ts.From, ts.To = &from, &to
	ts.FirstDiscovery = len(inPeriod) > 0 && inPeriod[0].Seq == 0
	base, err := e.store.Generation(ctx, name, from)
	if err != nil {
		return err
	}
	prev := &base
	if ts.FirstDiscovery {
		prev = nil
	}
	cause := map[string]v1alpha1.GroupAttribution{}
	latest := base
	for _, s := range inPeriod {
		g, err := e.store.Generation(ctx, name, s.Seq)
		if err != nil {
			return err
		}
		gs, err := e.generationSummary(ctx, prev, g, s)
		if err != nil {
			return err
		}
		ts.Generations = append(ts.Generations, v1alpha1.SummaryGeneration{
			Seq: gs.Seq, Trigger: gs.Trigger, CreatedAt: gs.CreatedAt, Summary: gs.Summary,
			Source: gs.Source, Trial: gs.Trial, Approval: gs.Approval, Run: gs.Run,
		})
		if err := recordCauses(cause, g); err != nil {
			return err
		}
		prev, latest = &g, g
	}
	if to == from {
		return nil
	}
	fa, err := generationFacts(base)
	if err != nil {
		return err
	}
	fb, err := generationFacts(latest)
	if err != nil {
		return err
	}
	facts, err := diffFacts(fa, fb)
	if err != nil {
		return err
	}
	ts.Facts = changedNames(facts)
	if accepted != nil {
		base = *accepted
	}
	objs, kinds, err := e.diffGenerations(ctx, base, latest)
	if err != nil {
		return err
	}
	ts.Kinds = kinds
	ts.Groups = changeGroups(objs, cause)
	ts.ObjectsChanged = len(objs.Added) + len(objs.Removed) + len(objs.Changed)
	return nil
}

// recordCauses notes, for each object a generation attributes or a
// revert or a trial wrote, the cause it records; a later generation's
// replaces an earlier one's, so the latest cause of each object is kept.
func recordCauses(cause map[string]v1alpha1.GroupAttribution, g store.Generation) error {
	list, err := generationAttributions(g)
	if err != nil {
		return err
	}
	for _, a := range list {
		ga := groupAttribution(a)
		if a.Confidence == v1alpha1.ConfidenceRun && a.Run != nil {
			seq := g.Seq
			ga.Source, ga.Run, ga.Generation = a.Run.Tool, cmp.Or(a.Run.Title, a.Run.ID), &seq
			ga.Note = strings.Join(a.Run.Notes, ", ")
		}
		cause[a.ID] = ga
	}
	if g.Trigger.Type != store.TriggerRevert && g.Trigger.Type != store.TriggerTrial {
		return nil
	}
	seq := g.Seq
	for _, c := range g.Changes {
		if c.Result == store.ChangeApplied {
			cause[c.ID] = v1alpha1.GroupAttribution{
				Confidence: v1alpha1.ConfidenceLemano, Source: string(g.Trigger.Type), Generation: &seq,
			}
		}
	}
	return nil
}

// packageSourceRank ranks the logs that record package operations: the
// package manager's own history names who asked and how, the low-level
// logs only what changed.
var packageSourceRank = map[string]int{"apt": 2, "dnf": 2, "dpkg": 1, "dnf-rpm": 1}

// groupAttribution keeps, of an object's attribution, what its group
// shares: the latest record of the kind its confidence comes from, best
// source first. The command line is left out.
func groupAttribution(a v1alpha1.Attribution) v1alpha1.GroupAttribution {
	out := v1alpha1.GroupAttribution{Confidence: a.Confidence}
	var pick *v1alpha1.Evidence
	switch a.Confidence {
	case v1alpha1.ConfidencePackage:
		for i := range a.Evidence {
			ev := &a.Evidence[i]
			if r := packageSourceRank[ev.Source]; r > 0 && (pick == nil || r >= packageSourceRank[pick.Source]) {
				pick = ev
			}
		}
	case v1alpha1.ConfidenceEvidence:
		for i := range a.Evidence {
			if ev := &a.Evidence[i]; ev.Source == "sudo" || ev.Source == "auditd" {
				pick = ev
			}
		}
	}
	if pick != nil {
		out.Source, out.User, out.Program, out.Action = pick.Source, pick.User, pick.Program, pick.Action
	}
	return out
}

// changeGroups groups the objects of a diff by kind, change and cause,
// the largest groups first. An object no generation attributes is
// unknown.
func changeGroups(d v1alpha1.ObjectDiff, cause map[string]v1alpha1.GroupAttribution) []v1alpha1.ChangeGroup {
	type key struct {
		kind, change, confidence, source, user, program, action, run, note string
		generation                                                         int64
	}
	byKey := map[key]*v1alpha1.ChangeGroup{}
	var order []key
	for _, c := range []struct {
		change string
		ids    []string
	}{{v1alpha1.ChangeAdded, d.Added}, {v1alpha1.ChangeRemoved, d.Removed}, {v1alpha1.ChangeChanged, d.Changed}} {
		for _, id := range c.ids {
			kind, _, _ := strings.Cut(id, "/")
			a, ok := cause[id]
			if !ok {
				a = v1alpha1.GroupAttribution{Confidence: v1alpha1.ConfidenceUnknown}
			}
			k := key{kind: kind, change: c.change, confidence: string(a.Confidence), source: a.Source,
				user: a.User, program: a.Program, action: a.Action, run: a.Run, note: a.Note, generation: -1}
			if a.Generation != nil {
				k.generation = *a.Generation
			}
			g, ok := byKey[k]
			if !ok {
				g = &v1alpha1.ChangeGroup{Kind: kind, Change: c.change, Attribution: a, Objects: []string{}}
				byKey[k] = g
				order = append(order, k)
			}
			g.Count++
			g.Objects = append(g.Objects, id)
		}
	}
	out := make([]v1alpha1.ChangeGroup, 0, len(order))
	for _, k := range order {
		g := byKey[k]
		slices.Sort(g.Objects)
		if len(g.Objects) > groupObjects {
			g.More = len(g.Objects) - groupObjects
			g.Objects = g.Objects[:groupObjects]
		}
		out = append(out, *g)
	}
	slices.SortStableFunc(out, func(x, y v1alpha1.ChangeGroup) int {
		return cmp.Or(cmp.Compare(y.Count, x.Count), strings.Compare(x.Kind, y.Kind), strings.Compare(x.Change, y.Change),
			strings.Compare(x.Objects[0], y.Objects[0]))
	})
	return out
}

// summaryPasses fills what the target's passes say: the latest complete
// one, and why the target was not seen as expected.
func (e *Engine) summaryPasses(ctx context.Context, ts *v1alpha1.TargetSummary, t v1alpha1.Target, now, since time.Time) error {
	passes, err := e.store.Passes(ctx, t.Metadata.Name, time.Time{})
	if err != nil {
		return err
	}
	// The runs of other tools in the period that wrote no generation:
	// one that changed nothing is worth a line, as is one not read after.
	for _, r := range runPasses(passes, nil) {
		if r.Generation == nil && !r.StartedAt.Before(since) {
			ts.Runs = append(ts.Runs, r)
		}
	}
	for i := len(passes) - 1; i >= 0; i-- {
		if r := passes[i].Result; r == store.PassChanged || r == store.PassUnchanged {
			at := passes[i].StartedAt
			ts.LastCompletePass = &at
			break
		}
	}
	if err := e.packageCheckNote(ctx, ts, t, now, since); err != nil {
		return err
	}
	if s := t.Status.Schedule; s != nil && s.Overdue && s.NextPassDue != nil {
		ts.Overdue = true
		ts.NotRead = append(ts.NotRead, v1alpha1.SummaryNotReadReason{Reason: v1alpha1.NotReadOverdue, Since: *s.NextPassDue})
	}
	if w := blindWindows(passes, storedInterval(t), now); len(w) > 0 && w[len(w)-1].To == nil {
		ts.NotRead = append(ts.NotRead, v1alpha1.SummaryNotReadReason{Reason: v1alpha1.NotReadBlindWindow, Since: w[len(w)-1].From})
	}
	if len(passes) == 0 {
		return nil
	}
	last := passes[len(passes)-1]
	switch last.Result {
	case store.PassUnreachable:
		r := v1alpha1.SummaryNotReadReason{Reason: v1alpha1.NotReadUnreachable}
		for i := len(passes) - 1; i >= 0 && passes[i].Result == store.PassUnreachable; i-- {
			r.Since = passes[i].StartedAt
			r.Passes++
		}
		ts.NotRead = append(ts.NotRead, r)
	case store.PassPartial:
		ts.NotRead = append(ts.NotRead, v1alpha1.SummaryNotReadReason{Reason: v1alpha1.NotReadPartial, Since: last.StartedAt})
	}
	if len(last.KindsFailed) > 0 {
		ts.NotRead = append(ts.NotRead, v1alpha1.SummaryNotReadReason{
			Reason: v1alpha1.NotReadKindsFailed, Since: last.StartedAt, Kinds: slices.Clone(last.KindsFailed),
		})
	}
	ts.GapsNotRead = gapsNotRead(last.Errors)
	for _, g := range ts.GapsNotRead {
		// hostKernel gaps never change, and files that hold credentials
		// are never read by design: counted, not noted.
		if g.Accepted && g.Reason != discovery.ReasonHostKernel && g.Reason != discovery.ReasonCredentials {
			ts.Notes = append(ts.Notes, fmt.Sprintf("%d not read, accepted: %s", g.Count, g.Reason))
		}
	}
	return nil
}

// gapsNotRead counts the errors of a pass by reason, apart from expected
// privilege gaps, in the order the reasons first appear.
func gapsNotRead(errs []store.PassError) []v1alpha1.NotReadGap {
	var out []v1alpha1.NotReadGap
	for _, e := range errs {
		if e.Expected {
			continue
		}
		reason := cmp.Or(e.Reason, discovery.ReasonOf(e.Kind, e.Scope, e.Message))
		i := slices.IndexFunc(out, func(g v1alpha1.NotReadGap) bool { return g.Reason == reason && g.Accepted == e.Accepted })
		if i < 0 {
			out = append(out, v1alpha1.NotReadGap{Reason: reason, Accepted: e.Accepted})
			i = len(out) - 1
		}
		out[i].Count++
	}
	return out
}

// summaryActions lists the commands that act on what a target's summary
// shows, each once: those its conditions ask for, the ones that look into
// why it was not read, the diff of its changes, and, since its baseline,
// accepting the changes or going back.
func summaryActions(ts v1alpha1.TargetSummary, withBaseline, noBaseline, changed bool) []string {
	name := ts.Name
	var out []string
	for _, c := range ts.Conditions {
		out = append(out, conditionActions(name, c)...)
	}
	for _, r := range ts.NotRead {
		switch r.Reason {
		case v1alpha1.NotReadPartial, v1alpha1.NotReadKindsFailed:
			out = append(out, "lemano target show "+name)
		default:
			out = append(out, "lemano history "+name+" --passes")
		}
	}
	switch {
	case noBaseline:
		out = append(out, "lemano baseline "+name)
	case withBaseline && changed && ts.Baseline != nil:
		out = append(out, "lemano diff "+name+" --baseline", "lemano baseline "+name,
			"lemano revert "+name+" --to "+strconv.FormatInt(*ts.Baseline, 10))
	case changed && ts.From != nil && ts.To != nil && *ts.To > *ts.From:
		out = append(out, fmt.Sprintf("lemano diff %s %d %d", name, *ts.From, *ts.To))
	}
	var seen []string
	for _, a := range out {
		if !slices.Contains(seen, a) {
			seen = append(seen, a)
		}
	}
	return seen
}

// conditionActions returns the commands that answer a condition, by its
// type. The condition's message names them in full (the fingerprint to
// pin, a jump host, the trial when there are several).
func conditionActions(name string, c v1alpha1.Condition) []string {
	switch c.Type {
	case v1alpha1.ConditionIdentityChanged:
		return []string{"lemano target confirm-identity " + name}
	case v1alpha1.ConditionHostKeyChanged:
		return []string{"lemano target rekey " + name + " --fingerprint SHA256:..."}
	case v1alpha1.ConditionUnfinishedTrial:
		return []string{"lemano target end-trial " + name + " --undo", "lemano target end-trial " + name + " --keep"}
	}
	return nil
}

// headline says a summary in one line: "14 servers since yesterday
// 09:00: 1 with a condition, 1 not read, 2 changed, 10 unchanged." now
// is in the time zone the line speaks in.
func headline(s *v1alpha1.Summary, now time.Time) string {
	c := s.Counts
	noun := "servers"
	if c.Targets == 1 {
		noun = "server"
	}
	when := "since their baselines"
	if c.Targets == 1 {
		when = "since its baseline"
	}
	if s.Since != nil {
		when = "since " + sinceText(s.Since.In(now.Location()), now)
	}
	var parts []string
	if c.Attention == 1 {
		parts = append(parts, "1 with a condition")
	} else if c.Attention > 1 {
		parts = append(parts, strconv.Itoa(c.Attention)+" with conditions")
	}
	if c.NotRead > 0 {
		parts = append(parts, strconv.Itoa(c.NotRead)+" not read")
	}
	if c.NoBaseline > 0 {
		parts = append(parts, strconv.Itoa(c.NoBaseline)+" without a baseline")
	}
	if c.Changed > 0 {
		parts = append(parts, strconv.Itoa(c.Changed)+" changed")
	}
	if c.Unchanged > 0 {
		parts = append(parts, strconv.Itoa(c.Unchanged)+" unchanged")
	}
	line := fmt.Sprintf("%d %s %s", c.Targets, noun, when)
	if len(parts) > 0 {
		line += ": " + strings.Join(parts, ", ")
	}
	return line + "."
}

// sinceText says when a period started, as people say it: "09:00" today,
// "yesterday 09:00", else "2026-10-20 09:00".
func sinceText(t, now time.Time) string {
	ty, tm, td := t.Date()
	ny, nm, nd := now.Date()
	switch {
	case ty == ny && tm == nm && td == nd:
		return t.Format("15:04")
	case now.AddDate(0, 0, -1).Format(time.DateOnly) == t.Format(time.DateOnly):
		return "yesterday " + t.Format("15:04")
	}
	return t.Format("2006-01-02 15:04")
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/store"
)

// attributeToRun attributes the changes of a pass taken after a run of
// another tool to that run, when the pass before it was the run's own
// pass before: only then does the period since that pass hold the run
// and nothing older. Each changed object a hint names carries the hints'
// notes. The evidence the host's logs gave is kept as it is.
//
// In any other case, a pass after a run whose pass before failed or was
// not taken, say, the attributions are returned unchanged: the period
// then holds more than the run.
func (p *pass) attributeToRun(ctx context.Context, attrs []json.RawMessage, diff v1alpha1.ObjectDiff) ([]json.RawMessage, error) {
	if p.outside == nil || p.outside.Phase != v1alpha1.RunAfter {
		return attrs, nil
	}
	ok, err := p.followsRunBefore(ctx)
	if err != nil || !ok {
		return attrs, err
	}
	byID := map[string]v1alpha1.Attribution{}
	for _, raw := range attrs {
		var a v1alpha1.Attribution
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("decode attribution: %w", err)
		}
		byID[a.ID] = a
	}
	var out []json.RawMessage
	for _, ids := range [][]string{diff.Added, diff.Removed, diff.Changed} {
		for _, id := range ids {
			a, ok := byID[id]
			if !ok {
				a = v1alpha1.Attribution{ID: id, DetectedBy: p.rec.ID}
			}
			a.Confidence = v1alpha1.ConfidenceRun
			a.Run = &v1alpha1.RunAttribution{
				Tool: p.outside.Tool, ID: p.outside.ID, Title: p.outside.Title,
				Notes: hintNotes(p.outside.Hints, id),
			}
			b, err := json.Marshal(a)
			if err != nil {
				return nil, fmt.Errorf("encode attribution: %w", err)
			}
			out = append(out, b)
		}
	}
	return out, nil
}

// followsRunBefore reports whether the latest pass of the target before
// this one is the pass taken before the same run, and saw the target
// whole: it wrote a generation or found nothing changed.
func (p *pass) followsRunBefore(ctx context.Context) (bool, error) {
	passes, err := p.e.store.Passes(ctx, p.target.Name, p.start.Add(-maxRunWindow))
	if err != nil {
		return false, err
	}
	for i := len(passes) - 1; i >= 0; i-- {
		q := passes[i]
		if q.ID == p.rec.ID {
			continue
		}
		return q.OutsideRun == p.outside.ID && q.OutsidePhase == store.OutsideBefore &&
			(q.Generation != nil || q.Result == store.PassUnchanged), nil
	}
	return false, nil
}

// maxRunWindow bounds how long a run may last for its passes to bound
// it: past it, the changes are attributed as any others.
const maxRunWindow = 7 * 24 * time.Hour

// hintNotes returns the notes of the hints that name the object id,
// sorted, without repeats: a hint by object names it exactly, a hint by
// path names every object whose identity is the path or lies under it.
func hintNotes(hints []v1alpha1.RunHint, id string) []string {
	_, identity, _ := strings.Cut(id, "/")
	seen := map[string]bool{}
	for _, h := range hints {
		var match bool
		switch {
		case h.Object != "":
			match = h.Object == id
		case h.Path != "":
			p := strings.TrimRight(h.Path, "/")
			match = identity == h.Path || (p != "" && strings.HasPrefix(identity, p+"/"))
		}
		if match && h.Note != "" {
			seen[h.Note] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(seen))
}

// runRef is the API form of the outside run a generation records.
func runRef(o *store.OutsideRun) *v1alpha1.RunRef {
	if o == nil {
		return nil
	}
	return &v1alpha1.RunRef{Tool: o.Tool, ID: o.ID, Title: o.Title, Unit: o.Unit, Meta: maps.Clone(o.Meta), Outcome: o.Outcome}
}

// runName says which run it was and who ran it: "ansible run site.yml by
// alice".
func runName(tool, id, title, by string) string {
	s := tool + " run " + cmp.Or(title, id)
	if by != "" {
		s += " by " + by
	}
	return s
}

// runSummary names the run a generation of trigger run records.
func runSummary(g store.Generation) string {
	o := g.Trigger.Outside
	if o == nil {
		return ""
	}
	var by string
	if g.Trigger.Actor != nil {
		by = g.Trigger.Actor.ID
	}
	return runName(o.Tool, o.ID, o.Title, by) + runOutcomeText(o.Outcome)
}

// runFailed reports whether a run ended badly on the host.
func runFailed(outcome string) bool {
	return outcome == v1alpha1.RunOutcomeFailed || outcome == v1alpha1.RunOutcomeUnreachable
}

// runOutcomeText says how a run ended when it did not end well: " (failed
// on the host)". An ok or unknown outcome says nothing.
func runOutcomeText(outcome string) string {
	switch outcome {
	case v1alpha1.RunOutcomeFailed:
		return " (failed on the host)"
	case v1alpha1.RunOutcomeUnreachable:
		return " (host unreachable during the run)"
	}
	return ""
}

// runChanges says what a generation read after a run holds, plainly: "2
// added, 3 changed", with the facts that changed.
func runChanges(facts []string, objs v1alpha1.ObjectDiff) string {
	var parts []string
	for _, c := range []struct {
		n    int
		verb string
	}{{len(objs.Added), "added"}, {len(objs.Removed), "removed"}, {len(objs.Changed), "changed"}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c.n, c.verb))
		}
	}
	if len(facts) > 0 {
		parts = append(parts, "facts changed: "+strings.Join(facts, ", "))
	}
	if len(parts) == 0 {
		return "nothing changed"
	}
	return strings.Join(parts, ", ")
}

// runAttributionNote says how the changes of a generation read after a
// run are attributed: "; all 5 by the run, 4 matched to the task that
// made them". The noun is the run's own unit, "step" when it gave none.
func runAttributionNote(c *v1alpha1.AttributionCounts, o *store.OutsideRun) string {
	if c == nil {
		return ""
	}
	total := c.Run + c.Package + c.Evidence + c.Unknown
	if c.Run == 0 {
		return fmt.Sprintf("; not attributed to the run (no pass was taken just before it): %d package, %d evidence, %d unknown",
			c.Package, c.Evidence, c.Unknown)
	}
	unit := "step"
	if o != nil && o.Unit != "" {
		unit = o.Unit
	}
	all := fmt.Sprintf("all %d", c.Run)
	if c.Run != total {
		all = fmt.Sprintf("%d of %d", c.Run, total)
	}
	return fmt.Sprintf("; %s by the run, %d matched to the %s that made them", all, c.Named, unit)
}

// runPasses lists the passes taken right after a run of another tool,
// with a summary for each that wrote no generation; one that wrote a
// generation takes that generation's summary.
func runPasses(passes []store.Pass, gens []v1alpha1.GenerationSummary) []v1alpha1.RunPass {
	bySeq := map[int64]string{}
	for _, g := range gens {
		bySeq[g.Seq] = g.Summary
	}
	var out []v1alpha1.RunPass
	for _, p := range passes {
		if p.OutsidePhase != store.OutsideAfter {
			continue
		}
		rp := v1alpha1.RunPass{
			PassID: p.ID, StartedAt: p.StartedAt, Tool: p.OutsideTool, ID: p.OutsideRun,
			Title: p.OutsideTitle, Unit: p.OutsideUnit, By: p.OutsideBy, Outcome: p.OutsideOutcome,
			Result: v1alpha1.PassResult(p.Result), Generation: p.Generation,
		}
		name := runName(p.OutsideTool, p.OutsideRun, p.OutsideTitle, p.OutsideBy) + runOutcomeText(p.OutsideOutcome)
		switch {
		case p.Generation != nil:
			rp.Summary = bySeq[*p.Generation]
		case p.Result == store.PassUnchanged:
			rp.Summary = name + ": nothing changed"
		default:
			rp.Summary = name + ": not read after the run (" + string(p.Result) + ")"
		}
		out = append(out, rp)
	}
	return out
}

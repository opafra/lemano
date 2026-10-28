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
	return &v1alpha1.RunRef{Tool: o.Tool, ID: o.ID, Title: o.Title, Meta: maps.Clone(o.Meta)}
}

// runSummary says what a generation of trigger run records, before the
// rest of its summary: "ansible run site.yml by alice".
func runSummary(g store.Generation) string {
	o := g.Trigger.Outside
	if o == nil {
		return ""
	}
	s := o.Tool + " run " + cmp.Or(o.Title, o.ID)
	if g.Trigger.Actor != nil && g.Trigger.Actor.ID != "" {
		s += " by " + g.Trigger.Actor.ID
	}
	return s
}

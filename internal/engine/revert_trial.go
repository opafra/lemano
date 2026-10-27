// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/store"
)

// trialMargin is how long after a trial's window the engine waits before
// it reads what the host did: the host's timer starts a little after the
// engine's clock says, and the two clocks may differ.
const trialMargin = time.Minute

// pendingTrial returns the latest trial generation of a target when its
// outcome is still pending, or nil.
func (e *Engine) pendingTrial(ctx context.Context, name string) (*store.Generation, error) {
	sums, err := e.store.History(ctx, name)
	if err != nil {
		return nil, err
	}
	for i := len(sums) - 1; i >= 0; i-- {
		if sums[i].Trigger != store.TriggerTrial {
			continue
		}
		g, err := e.store.Generation(ctx, name, sums[i].Seq)
		if err != nil {
			return nil, err
		}
		if g.Trial == nil || g.Trial.Outcome != store.TrialPending {
			return nil, nil
		}
		return &g, nil
	}
	return nil, nil
}

// expiredTrial returns the pending trial of a target once its window has
// ended, or nil.
func (e *Engine) expiredTrial(ctx context.Context, name string) (*store.Generation, error) {
	g, err := e.pendingTrial(ctx, name)
	if err != nil || g == nil {
		return nil, err
	}
	if e.now().Before(g.Trial.ExpiresAt.Add(trialMargin)) {
		return nil, nil
	}
	return g, nil
}

// settleTrial records what became of a trial that was not confirmed,
// from what the pass read: every change undone by the host, some of them
// or none (the host lost its timer, for example in a reboot).
func (e *Engine) settleTrial(ctx context.Context, p *pass, trial *store.Generation) error {
	undone, kept := 0, 0
	for _, c := range trial.Changes {
		if c.Result != store.ChangeApplied || strings.HasPrefix(c.ID, serviceKind+"/") {
			continue
		}
		same, err := e.sameObject(ctx, c.ID, trial.Objects, p.observed.objects)
		if err != nil {
			return err
		}
		if same {
			undone++
		} else {
			kept++
		}
	}
	outcome := store.TrialReverted
	switch {
	case undone == 0 && kept > 0:
		outcome = store.TrialNotReverted
	case undone > 0 && kept > 0:
		outcome = store.TrialPartlyReverted
	}
	g, err := e.store.LatestGeneration(ctx, p.target.Name)
	if err != nil {
		return err
	}
	t := *trial.Trial
	t.Outcome = outcome
	out := store.Generation{
		Target:      g.Target,
		TargetUID:   g.TargetUID,
		CreatedAt:   e.now(),
		Engine:      store.Engine{Version: e.version},
		Trigger:     store.Trigger{Type: store.TriggerTrial, Run: p.rec.Run, Via: e.via},
		Status:      store.StatusComplete,
		Observation: g.Observation,
		Objects:     g.Objects,
		Source:      trial.Source,
		Trial:       &t,
	}
	if e.actor != "" {
		out.Trigger.Actor = &store.Actor{Kind: "user", ID: e.actor}
	}
	written, err := e.store.AppendGeneration(context.WithoutCancel(ctx), out, nil)
	if err != nil {
		return err
	}
	e.log.Info("trial settled", "target", p.target.Name, "trial", t.ID, "outcome", outcome, "generation", written.Seq)
	return nil
}

// sameObject reports whether an object is in the same state in two
// object maps, by what a revert writes: a file's content, owner, group
// and mode, a kernel parameter's live value. Absent in both is the same.
func (e *Engine) sameObject(ctx context.Context, key string, a, b map[string]canonical.Digest) (bool, error) {
	ha, inA := a[key]
	hb, inB := b[key]
	if !inA || !inB {
		return inA == inB, nil
	}
	if ha == hb {
		return true, nil
	}
	ra, err := e.readRecord(ctx, key, ha)
	if err != nil {
		return false, err
	}
	rb, err := e.readRecord(ctx, key, hb)
	if err != nil {
		return false, err
	}
	sa, sb := statusOf(ra), statusOf(rb)
	if strings.HasPrefix(key, sysctlKind+"/") {
		return str(sa, "live") == str(sb, "live"), nil
	}
	return str(sa, files.TypeField) == str(sb, files.TypeField) && sameFile(sa, sb), nil
}

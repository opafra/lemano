// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

// unfinishedTrialCondition sets or clears the UnfinishedTrial condition
// from the trial folders a pass found with nothing left to finish them;
// failed names those whose undo began and did not end. While the same
// trials are found in the same state, the condition keeps its first time.
func unfinishedTrialCondition(conds []condition, ids, failed []string, name string, now time.Time) []condition {
	if len(ids) == 0 {
		return removeCondition(conds, v1alpha1.ConditionUnfinishedTrial)
	}
	observed := strings.Join(ids, " ")
	which := ""
	if len(ids) > 1 {
		which = " --trial ID"
	}
	msg := fmt.Sprintf("an unfinished trial was found on the host (%s, in /var/lib/lemano/trial): its timer is gone and "+
		"nothing undid it at boot, so its files may be the unconfirmed ones; put the files back with: lemano target end-trial %s --undo%s, "+
		"or keep the current files with: lemano target end-trial %s --keep%s", observed, name, which, name, which)
	if len(failed) > 0 {
		msg = fmt.Sprintf("the undo of a trial did not finish on the host (%s, in /var/lib/lemano/trial): some files may be the unconfirmed ones "+
			"and others restored; run the undo again with: lemano target end-trial %s --undo%s", strings.Join(failed, " "), name, which)
	}
	if c, had := findCondition(conds, v1alpha1.ConditionUnfinishedTrial); had && c.Observed == observed && c.Message == msg {
		return conds
	}
	return setCondition(conds, condition{
		Type:               v1alpha1.ConditionUnfinishedTrial,
		Status:             "True",
		Reason:             "TrialNotFinished",
		Message:            msg,
		LastTransitionTime: now.UTC(),
		Observed:           observed,
	})
}

// EndTrialInput is a request to finish an unfinished trial, with the
// target files loaded.
type EndTrialInput struct {
	Targets []targets.Target
	Request v1alpha1.EndTrialRequest
}

// EndTrial finishes a trial that a pass found on the host with nothing
// left to finish it: it runs the trial's undo script, or keeps the files
// and removes the folder, records the outcome when the trial is in the
// target's history, and runs a pass, which clears the condition.
func (e *Engine) EndTrial(ctx context.Context, in EndTrialInput) (*v1alpha1.EndTrialResponse, error) {
	req := in.Request
	if req.Undo == req.Keep {
		return nil, invalidf("give --undo or --keep")
	}
	if e.writeStep == nil {
		return nil, ErrNoWriteStep
	}
	t, err := pickTarget(in.Targets, req.Name)
	if err != nil {
		return nil, err
	}
	st, err := e.store.Target(ctx, t.Name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("target %s: %w: it has not been discovered", t.Name, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	conds, err := readConditions(st)
	if err != nil {
		return nil, err
	}
	c, had := findCondition(conds, v1alpha1.ConditionUnfinishedTrial)
	if !had {
		return nil, &noUnfinishedTrialError{target: t.Name}
	}
	ids := strings.Fields(c.Observed)
	id := req.ID
	switch {
	case id == "" && len(ids) == 1:
		id = ids[0]
	case id == "":
		return nil, &unfinishedTrialError{target: t.Name, ids: ids, endTrial: true}
	case !slices.Contains(ids, id):
		return nil, invalidf("target %s has no unfinished trial %s; it has %s", t.Name, id, c.Observed)
	}
	conn, err := e.connect(false)
	if err != nil {
		return nil, err
	}
	lk, err := e.locker.Acquire(ctx, t.Name, "end-trial")
	if err != nil {
		return nil, err
	}
	defer e.release(ctx, t.Name, lk)

	ct, _, err := e.resolve(ctx, t.ToConnector())
	if err != nil {
		return nil, err
	}
	sess, err := conn.Open(ctx, ct)
	if err != nil {
		return nil, err
	}
	resp := &v1alpha1.EndTrialResponse{Target: t.Name, ID: id, Action: "keep"}
	var a WriteAnswer
	if req.Undo {
		resp.Action = "undo"
		a, err = e.writeStep.Undo(ctx, sess, id, writeSudo(t))
	} else {
		a, err = e.writeStep.Confirm(ctx, sess, id, writeSudo(t))
	}
	_ = sess.Close()
	if err != nil {
		return resp, err
	}
	resp.Result, resp.Reason = a.Status, a.Reason

	run := newID("run")
	own := map[string]bool{}
	trialGen, err := e.trialGeneration(ctx, t.Name, id)
	if err != nil {
		return resp, err
	}
	if trialGen != nil {
		for _, ch := range trialGen.Changes {
			own[ch.ID] = true
		}
	}
	after := e.passLocked(ctx, run, conn, t, passOptions{own: own, fastOnly: true})
	resp.After = &after.result
	if a.Status == store.ChangeApplied && trialGen != nil {
		outcome := store.TrialConfirmed
		if req.Undo {
			outcome = store.TrialUndone
		}
		g, err := e.store.LatestGeneration(ctx, t.Name)
		if err != nil {
			return resp, err
		}
		tr := *trialGen.Trial
		tr.Outcome = outcome
		out := store.Generation{
			Target: g.Target, TargetUID: g.TargetUID, CreatedAt: e.now(),
			Engine:      store.Engine{Version: e.version},
			Trigger:     store.Trigger{Type: store.TriggerTrial, Run: run, Via: e.via},
			Status:      store.StatusComplete,
			Observation: g.Observation, Objects: g.Objects, Source: trialGen.Source, Trial: &tr,
		}
		if e.actor != "" {
			out.Trigger.Actor = &store.Actor{Kind: "user", ID: e.actor}
		}
		written, err := e.store.AppendGeneration(context.WithoutCancel(ctx), out, nil)
		if err != nil {
			return resp, err
		}
		seq := written.Seq
		resp.Generation = &seq
	}
	return resp, nil
}

// trialGeneration returns the generation that started the trial id, or
// nil when the target's history has none.
func (e *Engine) trialGeneration(ctx context.Context, name, id string) (*store.Generation, error) {
	sums, err := e.store.History(ctx, name)
	if err != nil {
		return nil, err
	}
	// A trial whose outcome is already recorded (kept or undone by an
	// earlier command, with its folder left on the host) gets no second
	// outcome: the files are still kept or undone on the host, and the
	// history keeps the first.
	var pending *store.Generation
	for _, s := range sums {
		if s.Trigger != store.TriggerTrial {
			continue
		}
		g, err := e.store.Generation(ctx, name, s.Seq)
		if err != nil {
			return nil, err
		}
		if g.Trial == nil || g.Trial.ID != id {
			continue
		}
		if g.Trial.Outcome != store.TrialPending {
			return nil, nil
		}
		if pending == nil {
			pending = &g
		}
	}
	return pending, nil
}

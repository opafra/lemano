// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/store"
)

// freshLoginWait bounds how long the fresh login after a trial's write is
// tried again when the connection is refused or cut: sshd refuses
// connections for a moment while it reloads. A refused authentication is
// not tried again: that is the lockout a trial exists for.
const freshLoginWait = 20 * time.Second

// writeRevert runs the write step, records the revert, checks a trial's
// fresh login, and runs the last pass. approval says how the plan was
// approved.
func (e *Engine) writeRevert(ctx context.Context, log *slog.Logger, conn connector.Connector, before *pass, latest store.Generation, n store.Generation,
	plan *revertPlan, opts revertOptions, ui RevertPrompter, approval string, resp *v1alpha1.RevertResponse,
) error {
	t := before.target
	sudo := writeSudo(t)
	req := WriteRequest{Helpers: e.kinds.Helpers(), Timeout: t.Connector.Timeouts.WithDefaults().Pass}
	if plan.api.Trial != nil {
		id, err := e.writeStep.NewTrialID()
		if err != nil {
			return err
		}
		req.Trial = &WriteTrial{ID: id, Window: opts.window}
	}
	defer func() {
		for _, c := range req.Changes {
			clear(c.Content)
		}
	}()
	for _, s := range plan.steps {
		c := WriteChange{Op: s.op, Subject: s.name, Mode: s.mode, Owner: s.owner, Group: s.group,
			Validator: s.validator, Expect: s.expected, Value: s.value}
		if s.op == stepReload && (s.name == "ssh.service" || s.name == "sshd.service") {
			c.Port, c.Address = connectsTo(before.ct)
		}
		if s.op == stepWrite {
			content, err := e.store.Blob(ctx, s.blob)
			if err != nil {
				return fmt.Errorf("the stored content of %s: %w", s.name, err)
			}
			c.Content = content
		}
		req.Changes = append(req.Changes, c)
	}

	// The write session is a connection of its own, through the same
	// route as the pass: the plan may have waited for the operator. It
	// stays open until the trial is settled: it is the way back in when
	// the fresh login fails.
	sess, err := conn.Open(ctx, before.ct)
	if err != nil {
		return fmt.Errorf("connect to write: %w", err)
	}
	defer func() {
		if cerr := sess.Close(); cerr != nil {
			log.Warn("close the write session", "error", cerr)
		}
	}()
	answers, runErr := e.writeStep.Run(ctx, sess, req, sudo)
	if errors.Is(runErr, connector.ErrSudoNotPermitted) {
		// Nothing ran on the host.
		return fmt.Errorf("write on %s: %w", t.Name, runErr)
	}
	resp.Written = true
	if runErr != nil {
		log.Warn("the write step did not finish", "error", runErr)
		answers = nil
	}
	expires := e.now().Add(opts.window)
	answerFor := func(op byte, subject string) (WriteAnswer, bool) {
		for _, a := range answers {
			if a.Op == op && a.Subject == subject {
				return a, true
			}
		}
		return WriteAnswer{}, false
	}

	// The trial's own answer: if the host could not set it up, it wrote
	// nothing.
	trialID := ""
	trialOK, trialReason := false, ""
	// When the step did not finish, the host may have armed the trial
	// before the answers were lost: its ID is kept, so that the trial can
	// be ended by hand.
	trialUnknown := req.Trial != nil && runErr != nil
	if req.Trial != nil {
		trialID = req.Trial.ID
		a, ok := answerFor(stepTrial, trialID)
		trialOK = ok && a.Status == store.ChangeApplied
		if trialOK && a.UndoIn > 0 {
			// The host times the trial in whole minutes (at): the undo
			// comes when it said, which is later than the window.
			expires = e.now().Add(a.UndoIn)
		}
		if ok && !trialOK {
			trialReason = "the trial could not be set up on the host"
			if a.Reason != "" {
				trialReason += ": " + a.Reason
			}
		}
	}
	own := map[string]bool{}
	applied := 0
	hostSaid := ""
	for _, s := range plan.steps {
		c := &plan.api.Changes[s.index]
		a, answered := answerFor(s.op, s.name)
		switch {
		case trialReason != "":
			c.Result, c.Reason = v1alpha1.ResultSkipped, trialReason
		case !answered:
			c.Result = v1alpha1.ResultUnknown
			c.Reason = "the host's answer is not known"
			if runErr != nil {
				c.Reason += ": " + runErr.Error()
			}
		default:
			c.Result, c.Reason = a.Status, a.Reason
			if s.op == stepReload && a.Status == v1alpha1.ResultFailed {
				switch a.Reason {
				case reasonListenUndone, reasonListenUndoFailed:
					hostSaid = a.Reason
				}
			}
			if a.Status == v1alpha1.ResultSkipped && a.Reason == reasonStale {
				c.Reason = v1alpha1.ReasonChangedSincePreview
			}
		}
		if c.Result == v1alpha1.ResultApplied {
			applied++
		}
		if c.Result != v1alpha1.ResultSkipped {
			// What may have changed on the host is Lemano's own change.
			own[c.ID] = true
		}
	}
	if trialOK && applied == 0 {
		// Nothing changed: a trial left armed would only put back what
		// is already there. It is cancelled at once.
		trialOK = false
		if a, err := e.writeStep.Confirm(ctx, sess, trialID, sudo); err != nil || a.Status != store.ChangeApplied {
			log.Warn("cancel the trial that applied nothing; the host's timer remains", "trial", trialID, "error", err, "answer", a.Reason)
		}
	}
	// The generation records every change of the plan: those skipped
	// before writing too, with their reason.
	changes := make([]store.Change, 0, len(plan.api.Changes))
	for i := range plan.api.Changes {
		c := &plan.api.Changes[i]
		switch {
		case c.Skip != "":
			c.Result, c.Reason = v1alpha1.ResultSkipped, c.Skip
		case c.Result == "":
			// A kernel parameter whose live value was already right:
			// only its files were written.
			continue
		}
		changes = append(changes, store.Change{ID: c.ID, Op: c.Op, Result: c.Result, Reason: c.Reason})
	}
	status := store.StatusComplete
	switch {
	case applied == 0:
		status = store.StatusFailed
	case applied < len(plan.steps):
		status = store.StatusPartial
	}
	resp.Status = string(status)
	g := store.Generation{
		Target:      t.Name,
		TargetUID:   latest.TargetUID,
		CreatedAt:   e.now(),
		Engine:      store.Engine{Version: e.version},
		Trigger:     store.Trigger{Type: store.TriggerRevert, Run: before.rec.Run, Via: e.via},
		Status:      status,
		Observation: latest.Observation,
		Objects:     latest.Objects,
		Source:      &store.Parent{Seq: n.Seq, Hash: n.Hash},
		Approval:    approval,
		Changes:     changes,
	}
	if e.actor != "" {
		g.Trigger.Actor = &store.Actor{Kind: "user", ID: e.actor}
	}
	if trialOK || trialUnknown {
		g.Trigger.Type = store.TriggerTrial
		g.Trial = &store.Trial{ID: trialID, Window: int64(opts.window / time.Second), ExpiresAt: expires, Outcome: store.TrialPending}
	}
	written, err := e.store.AppendGeneration(context.WithoutCancel(ctx), g, nil)
	if err != nil {
		return err
	}
	seq := written.Seq
	resp.Generation = &seq
	log.Info("revert recorded", "generation", seq, "status", status, "applied", applied, "changes", len(plan.steps))

	if trialUnknown {
		// Whether the trial was armed is not known: it is recorded as
		// pending, and the operator is told how to end it. Nothing more
		// can be read through a step that did not finish.
		resp.Trial = &v1alpha1.TrialStatus{ID: trialID, Window: opts.window.String(), ExpiresAt: expires.UTC(), Generation: seq, Outcome: v1alpha1.TrialPending}
		resp.Trial.ConfirmError = targetError(t.Name, fmt.Errorf(
			"the write step did not finish, so a trial may be armed on the host; it undoes the change when its window ends, or end it now with \"lemano target end-trial %s --undo\" or \"--keep\": %w",
			t.Name, runErr))
		return nil
	}

	if trialOK {
		resp.Trial = &v1alpha1.TrialStatus{ID: trialID, Window: opts.window.String(), ExpiresAt: expires.UTC(), Generation: seq, Outcome: v1alpha1.TrialPending}
		switch hostSaid {
		case reasonListenUndone:
			// The host saw that the SSH server no longer listens where the
			// target connects and undid the trial itself; nobody had to
			// log in to ask for it.
			resp.Trial.UndoneByHost = true
			if err := e.recordTrialOutcome(ctx, before, written, store.TrialUndone, ""); err != nil {
				resp.Trial.UndoError = targetError(t.Name, fmt.Errorf("the trial was undone on the host but could not be recorded: %w", err))
			}
			resp.Trial.Outcome = v1alpha1.TrialUndone
			after := e.passLocked(ctx, before.rec.Run, conn, t, passOptions{own: own, fastOnly: true})
			resp.After = &after.result
			return nil
		case reasonListenUndoFailed:
			// The timer was stopped and the undo failed: nothing will undo
			// the change on its own. Say so.
			resp.Trial.Outcome = v1alpha1.TrialPending
			resp.Trial.NoTimer = true
			resp.Trial.UndoError = targetError(t.Name, errors.New(hostSaid))
			return nil
		}
		e.settleTrialNow(ctx, conn, sess, before, written, resp.Trial, ui)
		if resp.Trial.LoginError != nil && resp.Trial.Outcome == v1alpha1.TrialPending {
			// Neither way in works: nothing more can be read. The host
			// undoes the change when the window ends.
			return nil
		}
	}
	after := e.passLocked(ctx, before.rec.Run, conn, t, passOptions{own: own, fastOnly: true})
	resp.After = &after.result
	return nil
}

// sleepCtx waits for d, or until ctx ends.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// The reasons the write step gives when, after restarting the SSH server,
// the host finds that it does not listen where the target connects (the texts
// of write.sh).
const undoTimerStopped = "the timer was stopped"

const (
	reasonListenUndone     = "the SSH server did not listen on the target port after the restart; the host undid the trial at once"
	reasonListenUndoFailed = "the SSH server did not listen on the target port after the restart; the undo of the trial failed and its timer was stopped"
)

// connectsTo returns the port and the IP address (empty for a name) the
// target connects to, for the host's own check that its SSH server listens
// there. c is the connection as the pass resolved it, with the user's ssh
// configuration applied: its host name, port, jump hosts and proxy
// command. A target reached through a jump host or a proxy command is
// reached at an address the host cannot know: no port is returned.
func connectsTo(c connector.Target) (int, string) {
	if len(c.Jumps) > 0 || sshSettingOn(c.ProxyJump) || sshSettingOn(c.ProxyCommand) {
		return 0, ""
	}
	port := c.Port
	if port == 0 {
		port = connector.DefaultPort
	}
	if ip, err := netip.ParseAddr(c.Host); err == nil {
		return port, ip.String()
	}
	return port, ""
}

// sshSettingOn reports whether an OpenSSH setting that "none" turns off is
// set.
func sshSettingOn(v string) bool {
	return v != "" && !strings.EqualFold(v, "none")
}

// freshLogin opens a new connection through the same route and runs a
// command with the same privilege as the write, so that a change that cut
// access, or broke sudo, is caught. A connection refused or cut is tried
// again for up to freshLoginWait; a refused authentication is not.
func (e *Engine) freshLogin(ctx context.Context, conn connector.Connector, before *pass) (connector.Session, error) {
	deadline := e.now().Add(freshLoginWait)
	wait := time.Second
	for {
		sess, err := conn.Open(ctx, before.ct)
		if err == nil {
			var res connector.Result
			res, err = sess.Run(ctx, connector.Request{Script: []byte("exit 0\n"), Sudo: writeSudo(before.target)})
			if err == nil && res.ExitStatus != 0 {
				err = fmt.Errorf("the check after the login exited with status %d", res.ExitStatus)
			}
			if err == nil {
				return sess, nil
			}
			_ = sess.Close()
		}
		retry := (errors.Is(err, connector.ErrUnreachable) || errors.Is(err, connector.ErrTimeout)) && !errors.Is(err, connector.ErrAuth)
		if !retry || !e.now().Add(wait).Before(deadline) {
			return nil, err
		}
		e.log.Info("the fresh login was refused; trying again", "target", before.target.Name, "in", wait)
		if err := e.sleep(ctx, wait); err != nil {
			return nil, err
		}
		wait = min(2*wait, 5*time.Second)
	}
}

// settleTrialNow makes the fresh login and asks whether to keep the
// change. On yes it confirms the trial on the host; on any other answer,
// or when the fresh login fails, it undoes the trial at once through the
// fresh session, or through the write session when there is none. Each
// outcome is recorded; when neither way works, the host's timer undoes
// the change at the end of the window.
func (e *Engine) settleTrialNow(ctx context.Context, conn connector.Connector, writeSess connector.Session, before *pass, trialGen store.Generation, ts *v1alpha1.TrialStatus, ui RevertPrompter) {
	t := before.target
	sudo := writeSudo(t)
	sess, err := e.freshLogin(ctx, conn, before)
	if err != nil {
		ts.LoginError = targetError(t.Name, fmt.Errorf("fresh login after the trial's write: %w", err))
		e.undoTrial(ctx, writeSess, before, trialGen, ts)
		return
	}
	defer func() { _ = sess.Close() }()
	approval, err := ui.KeepTrial(ctx, ts)
	if err != nil {
		e.log.Warn("trial not confirmed", "target", t.Name, "error", err)
	}
	if approval == "" {
		e.undoTrial(ctx, sess, before, trialGen, ts)
		return
	}
	a, err := e.writeStep.Confirm(ctx, sess, ts.ID, sudo)
	if err == nil && a.Status != store.ChangeApplied {
		err = fmt.Errorf("the host did not confirm the trial: %s", a.Reason)
	}
	if err != nil {
		ts.ConfirmError = targetError(t.Name, err)
		return
	}
	if err := e.recordTrialOutcome(ctx, before, trialGen, store.TrialConfirmed, approval); err != nil {
		ts.ConfirmError = targetError(t.Name, fmt.Errorf("the trial is confirmed on the host but could not be recorded: %w", err))
	}
	ts.Outcome = v1alpha1.TrialConfirmed
	ts.Approval = approval
}

// undoTrial undoes a trial at once on the host and records it. When the
// undo cannot run, the trial stays pending and the host's timer undoes it.
func (e *Engine) undoTrial(ctx context.Context, sess connector.Session, before *pass, trialGen store.Generation, ts *v1alpha1.TrialStatus) {
	t := before.target
	a, err := e.writeStep.Undo(ctx, sess, ts.ID, writeSudo(t))
	if err == nil && a.Status != store.ChangeApplied {
		err = fmt.Errorf("the host did not undo the trial: %s", a.Reason)
	}
	if err != nil {
		ts.UndoError = targetError(t.Name, err)
		// The host stops the timer before it runs the undo: when the undo
		// then failed, nothing will undo the change on its own.
		ts.NoTimer = strings.Contains(a.Reason, undoTimerStopped)
		e.log.Warn("undo the trial at once", "target", t.Name, "error", err, "timerStopped", ts.NoTimer)
		return
	}
	if err := e.recordTrialOutcome(ctx, before, trialGen, store.TrialUndone, ""); err != nil {
		ts.UndoError = targetError(t.Name, fmt.Errorf("the trial was undone on the host but could not be recorded: %w", err))
	}
	ts.Outcome = v1alpha1.TrialUndone
}

// recordTrialOutcome writes the generation that records what became of a
// trial, with how it was confirmed when it was.
func (e *Engine) recordTrialOutcome(ctx context.Context, before *pass, trialGen store.Generation, outcome, approval string) error {
	tr := *trialGen.Trial
	tr.Outcome = outcome
	g := store.Generation{
		Target:      trialGen.Target,
		TargetUID:   trialGen.TargetUID,
		CreatedAt:   e.now(),
		Engine:      store.Engine{Version: e.version},
		Trigger:     store.Trigger{Type: store.TriggerTrial, Run: before.rec.Run, Via: e.via, Actor: trialGen.Trigger.Actor},
		Status:      store.StatusComplete,
		Observation: trialGen.Observation,
		Objects:     trialGen.Objects,
		Source:      trialGen.Source,
		Approval:    approval,
		Trial:       &tr,
	}
	_, err := e.store.AppendGeneration(context.WithoutCancel(ctx), g, nil)
	return err
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

// RevertPrompter answers what a revert asks while it holds the target's
// lock.
type RevertPrompter interface {
	// ApproveRevert is shown the plan and says how it was approved
	// (v1alpha1.ApprovalTyped, ApprovalAutoApprove or ApprovalExpectPlan),
	// or "" for no. A request with an ExpectPlan is asked only when the
	// plan has that digest.
	ApproveRevert(ctx context.Context, plan *v1alpha1.RevertPlan) (string, error)
	// KeepTrial is asked once a fresh login after a trial's write
	// succeeded, and says how the change was kept
	// (v1alpha1.ApprovalTyped or ApprovalAutoConfirm), or "" for no: the
	// trial is then undone at once.
	KeepTrial(ctx context.Context, trial *v1alpha1.TrialStatus) (string, error)
}

// RevertInput is a revert request with its target files loaded.
type RevertInput struct {
	Targets []targets.Target
	Request v1alpha1.RevertRequest
}

// ErrNoWriteStep means the engine was built without the write step.
var ErrNoWriteStep = errors.New("this engine has no write step")

// revertOptions are a request's checked options.
type revertOptions struct {
	window time.Duration
}

// checkRevert checks a request before anything is read or connected.
func checkRevert(req v1alpha1.RevertRequest) (revertOptions, error) {
	var o revertOptions
	if req.Name == "" {
		return o, invalidf("a revert needs a target")
	}
	if req.To < 0 {
		return o, invalidf("--to must be a generation number (0, 1, 2, ...), got %d", req.To)
	}
	if !req.Content.Valid() {
		return o, invalidf("unknown content mode %q", req.Content)
	}
	if req.ExpectPlan != "" && !v1alpha1.ValidPlanDigest(req.ExpectPlan) {
		return o, invalidf("%q is not a plan digest: want hmac-sha256: and 64 lowercase hexadecimal digits, as a revert prints it", req.ExpectPlan)
	}
	for _, p := range req.Paths {
		if !path.IsAbs(p) || path.Clean(p) != p || strings.ContainsAny(p, "\x00\n") {
			return o, invalidf("%q is not an absolute, clean path", p)
		}
	}
	for _, k := range req.SysctlKeys {
		if k == "" || strings.ContainsAny(k, " \t\n=\x00") {
			return o, invalidf("%q is not a kernel parameter name", k)
		}
	}
	switch req.Trial {
	case v1alpha1.TrialAuto, v1alpha1.TrialOn, v1alpha1.TrialOff:
	default:
		return o, invalidf("unknown trial mode %q", req.Trial)
	}
	o.window = v1alpha1.DefaultTrialWindow
	if req.TrialWindow != "" {
		if req.Trial == v1alpha1.TrialOff {
			return o, invalidf("a trial window cannot be given without a trial")
		}
		d, err := time.ParseDuration(req.TrialWindow)
		if err != nil {
			return o, invalidf("trial window %q is not a duration such as 10m", req.TrialWindow)
		}
		if d < v1alpha1.MinTrialWindow || d > v1alpha1.MaxTrialWindow || d%time.Second != 0 {
			return o, invalidf("trial window %s is out of range: from 1m to 60m, in whole seconds", d)
		}
		o.window = d
	}
	return o, nil
}

// Revert puts the files and kernel parameters of a target back to how a
// generation recorded them.
//
// It takes the target's lock, runs a fresh pass, which records the live
// state as discover does, and plans against that pass: the plan is what
// the prompter approves. The write step then refuses, file by file, a
// file whose content changed since the pass. The revert is recorded as a
// generation of trigger revert (or trial), with the source generation and
// a result per change, and a last pass records the state it left.
//
// A response with Cancelled set, or a dry run, wrote nothing. The error
// is for a revert that could not be planned or written.
func (e *Engine) Revert(ctx context.Context, in RevertInput, ui RevertPrompter) (*v1alpha1.RevertResponse, error) {
	req := in.Request
	opts, err := checkRevert(req)
	if err != nil {
		return nil, err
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
	n, err := e.store.Generation(ctx, t.Name, req.To)
	if err != nil {
		return nil, err
	}
	if n.TargetUID != st.UID {
		return nil, invalidf("generation %d of %s belongs to an earlier life of the target (before a new machine identity was confirmed); it cannot be put back on this machine", n.Seq, t.Name)
	}
	if !req.DryRun && e.writeStep == nil {
		return nil, ErrNoWriteStep
	}
	conn, err := e.connect(false)
	if err != nil {
		return nil, err
	}
	lk, err := e.locker.Acquire(ctx, t.Name, "revert")
	if err != nil {
		return nil, err
	}
	defer e.release(ctx, t.Name, lk)

	// A trial whose window is still open would undo the files under
	// this revert.
	pending, err := e.pendingTrial(ctx, t.Name)
	if err != nil {
		return nil, err
	}
	if pending != nil && e.now().Before(pending.Trial.ExpiresAt.Add(trialMargin)) {
		return nil, invalidf("a trial on %s (generation %d) is not confirmed; the host undoes it at %s. Run lemano discover %s after that, then revert again",
			t.Name, pending.Seq, pending.Trial.ExpiresAt.Add(trialMargin).UTC().Format(time.RFC3339), t.Name)
	}

	run := newID("run")
	log := e.log.With("target", t.Name, "run", run)
	before := e.passLocked(ctx, run, conn, t, passOptions{fastOnly: true})
	resp := &v1alpha1.RevertResponse{Before: before.result}
	if before.result.Error != nil {
		return resp, before.result.Error
	}
	if before.observed == nil {
		return resp, fmt.Errorf("the fresh pass of %s did not read the whole target (result %s): nothing is reverted", t.Name, before.rec.Result)
	}
	if ids := before.doc.Facts.UnfinishedTrials; len(ids) > 0 {
		// Its undo script would put back files this revert writes.
		return resp, invalidf("an unfinished trial is on %s (%s); finish it first with: lemano target end-trial %s --undo or --keep",
			t.Name, strings.Join(ids, " "), t.Name)
	}
	skipSysctl, err := unreadKinds(before, req)
	if err != nil {
		return resp, err
	}
	userOnly := t.Connector.Privilege == targets.PrivilegeUser
	if !userOnly && before.rec.Privilege == store.PrivilegeUser {
		return resp, fmt.Errorf("sudo -n is not permitted for %s on %s, and a revert writes as root; allow it, or declare the target with privilege: user", before.ct.Login(), t.Name)
	}
	latest, err := e.store.LatestGeneration(ctx, t.Name)
	if err != nil {
		return resp, err
	}
	excludes, err := e.contentExcludes(ctx, t.Name)
	if err != nil {
		return resp, err
	}
	ex := files.NewExcluder(t.Discovery.ExcludePaths)
	notRead := map[string]bool{}
	for _, nr := range before.observed.notRead {
		for _, id := range nr.Objects {
			notRead[id] = true
		}
	}
	plan, err := e.planRevert(ctx, planInput{
		req: req, n: n, live: before.observed.objects, sums: before.sums, liveAt: latest.Seq,
		notRead: notRead, userOnly: userOnly, login: before.ct.Login(), excluded: ex.Excluded, excludes: excludes,
		skipSysctl: skipSysctl,
	})
	if err != nil {
		return resp, err
	}
	resp.Plan = plan.api
	if err := e.decideTrial(plan, req, opts, userOnly); err != nil {
		return resp, err
	}
	digest, err := e.planDigest(plan, n.TargetUID, req.DeleteAdded)
	if err != nil {
		return resp, err
	}
	plan.api.PlanDigest = digest
	if plan.api.Pending() == 0 || req.DryRun {
		return resp, nil
	}
	if req.ExpectPlan != "" && req.ExpectPlan != digest {
		// What was approved is not what this run would do: nothing is
		// written, and the plan above is the one to approve.
		return resp, &v1alpha1.Error{
			Reason:  v1alpha1.ReasonConfirmationRequired,
			Message: fmt.Sprintf("the plan of the revert of %s to generation %d changed since it was approved: nothing was written", t.Name, req.To),
			Target:  t.Name,
		}
	}
	approval, err := ui.ApproveRevert(ctx, plan.api)
	if err != nil {
		return resp, err
	}
	switch approval {
	case "":
		resp.Cancelled = true
		return resp, nil
	case v1alpha1.ApprovalTyped, v1alpha1.ApprovalAutoApprove, v1alpha1.ApprovalExpectPlan:
	default:
		return resp, fmt.Errorf("unknown approval %q", approval)
	}
	// The record says what approved the plan: the digest when one was
	// given, and nothing else may claim to be it.
	if req.ExpectPlan != "" {
		approval = v1alpha1.ApprovalExpectPlan
	}
	if approval == v1alpha1.ApprovalExpectPlan && req.ExpectPlan != digest {
		return resp, fmt.Errorf("approval %q without the digest of this plan", approval)
	}
	resp.Approval = approval
	return resp, e.writeRevert(ctx, log, conn, before, latest, n, plan, opts, ui, approval, resp)
}

// pickTarget finds a target in the loaded files.
func pickTarget(ts []targets.Target, name string) (targets.Target, error) {
	for _, t := range ts {
		if t.Name == name {
			return t, nil
		}
	}
	return targets.Target{}, fmt.Errorf("target %s: %w in the target files", name, ErrNotFound)
}

// unreadKinds returns the kinds a revert writes that the fresh pass did
// not read: their objects are carried over from an earlier generation,
// or absent, and are not the live state. File is always needed, and
// Sysctl when parameters are named; on a whole revert a Sysctl that was
// not read is left out of the plan and named.
func unreadKinds(p *pass, req v1alpha1.RevertRequest) (skipSysctl bool, err error) {
	cov := p.observed.coverage
	if cov == nil {
		return false, nil
	}
	for _, list := range [][]string{cov.KindsFailed, cov.KindsSkipped, cov.KindsUnsupported} {
		for _, k := range list {
			switch {
			case k == fileKind, k == sysctlKind && len(req.SysctlKeys) > 0:
				return false, fmt.Errorf("the fresh pass of %s could not read %s, so its live state is not known: nothing is reverted", p.target.Name, k)
			case k == sysctlKind:
				skipSysctl = true
			}
		}
	}
	return skipSysctl, nil
}

// decideTrial sets the plan's trial: asked for, or because the revert
// writes a file that controls access, unless turned off.
func (e *Engine) decideTrial(plan *revertPlan, req v1alpha1.RevertRequest, opts revertOptions, userOnly bool) error {
	if req.Trial == v1alpha1.TrialOff || plan.api.Pending() == 0 {
		return nil
	}
	access := false
	for _, c := range plan.api.Changes {
		if c.Attempted() && c.Access {
			access = true
		}
	}
	if req.Trial != v1alpha1.TrialOn && !access {
		return nil
	}
	if userOnly {
		return invalidf("a trial needs root on the host, and %s runs with privilege: user; rerun with --no-trial to write without one", plan.api.Target)
	}
	plan.api.Trial = &v1alpha1.TrialPlan{Window: opts.window.String(), Asked: req.Trial == v1alpha1.TrialOn}
	return nil
}

// writeSudo is how the write step runs: as root through sudo, or as the
// login user for a target that runs with privilege user.
func writeSudo(t targets.Target) connector.SudoMode {
	if t.Connector.Privilege == targets.PrivilegeUser {
		return connector.SudoNever
	}
	return connector.SudoRequired
}

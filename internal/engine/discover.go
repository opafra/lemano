// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/dnfhistory"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

// DiscoverInput is a discovery request with its target files loaded.
type DiscoverInput struct {
	// Targets are the targets loaded from the files.
	Targets []targets.Target
	// Names, if set, are the targets to read, in this order.
	Names []string
	// Selector keeps the targets whose labels match; ignored with Names.
	Selector targets.Selector
	// AcceptNewHostKey pins unknown host keys instead of refusing them.
	AcceptNewHostKey bool
	// Parallel is how many targets are read at once; 0 means
	// v1alpha1.DefaultParallel.
	Parallel int
	// Run, if set, is the run of another tool the passes are taken
	// around (v1alpha1.DiscoverRequest.Run).
	Run *v1alpha1.OutsideRun
	// FullPackageCheck asks for the package manager's full check
	// (v1alpha1.DiscoverRequest.FullPackageCheck).
	FullPackageCheck bool
}

// Discover runs the identity pass on each selected target, at most
// Parallel at a time, and returns one result per target in selection
// order. A failure on one target never stops the others: it is reported
// in that target's result. The error is for a request that cannot run at
// all.
func (e *Engine) Discover(ctx context.Context, in DiscoverInput) (*v1alpha1.DiscoverResponse, error) {
	if in.Parallel < 0 {
		return nil, invalidf("--parallel must be at least 1, got %d", in.Parallel)
	}
	if in.Parallel == 0 {
		in.Parallel = v1alpha1.DefaultParallel
	}
	if len(in.Names) > 0 && !in.Selector.Empty() {
		return nil, invalidf("give target names or a selector, not both")
	}
	if in.Run != nil {
		if err := in.Run.Validate(); err != nil {
			return nil, invalidf("%s", err.Error())
		}
	}
	selected, err := e.selectTargets(ctx, in)
	if err != nil {
		return nil, err
	}
	conn, err := e.connect(in.AcceptNewHostKey)
	if err != nil {
		return nil, err
	}
	run := newID("run")
	resp := &v1alpha1.DiscoverResponse{Run: run, Results: make([]v1alpha1.DiscoverResult, len(selected))}
	e.log.Info("discover", "run", run, "targets", len(selected), "parallel", in.Parallel)

	// A bounded pool of workers: each takes the next target until none is
	// left or ctx ends. Every worker exits when the jobs channel closes.
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(in.Parallel, len(selected)) {
		wg.Go(func() {
			for i := range jobs {
				resp.Results[i] = e.discoverOne(ctx, run, conn, selected[i], passOptions{outside: in.Run, full: in.FullPackageCheck})
			}
		})
	}
	for i := range selected {
		if ctx.Err() != nil {
			resp.Results[i] = v1alpha1.DiscoverResult{Target: selected[i].Name, Error: APIError(ctx.Err())}
			continue
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return resp, nil
}

// selectTargets picks the targets a request names or selects.
func (e *Engine) selectTargets(ctx context.Context, in DiscoverInput) ([]targets.Target, error) {
	if len(in.Names) > 0 {
		byName := map[string]targets.Target{}
		for _, t := range in.Targets {
			byName[t.Name] = t
		}
		out := make([]targets.Target, 0, len(in.Names))
		seen := map[string]bool{}
		for _, n := range in.Names {
			t, ok := byName[n]
			if !ok {
				return nil, fmt.Errorf("target %s: %w in the target files", n, ErrNotFound)
			}
			if !seen[n] {
				seen[n] = true
				out = append(out, t)
			}
		}
		return out, nil
	}
	var out []targets.Target
	for _, t := range in.Targets {
		if in.Selector.Empty() {
			out = append(out, t)
			continue
		}
		derived, err := e.selectLabels(ctx, t.Name)
		if err != nil {
			return nil, err
		}
		if in.Selector.Matches(targets.MergeLabels(t.Labels, derived)) {
			out = append(out, t)
		}
	}
	return out, nil
}

// selectLabels returns the derived labels a target is selected by for a
// pass: those of its latest generation, completed by those of its latest
// complete generation when the latest is partial. A pass that could not
// read a fact (the OS, the architecture) does not make the target drop
// out of the selector that picks the passes that would read it again.
func (e *Engine) selectLabels(ctx context.Context, name string) (map[string]string, error) {
	g, facts, ok, err := e.latestFacts(ctx, name)
	if err != nil || !ok {
		return map[string]string{}, err
	}
	derived := targets.DerivedLabels(facts)
	if g.Status == store.StatusComplete {
		return derived, nil
	}
	sums, err := e.store.History(ctx, name)
	if err != nil {
		return nil, err
	}
	for i := len(sums) - 1; i >= 0; i-- {
		if sums[i].Status != store.StatusComplete {
			continue
		}
		prev, err := e.store.Generation(ctx, name, sums[i].Seq)
		if err != nil {
			return nil, err
		}
		f, err := generationFacts(prev)
		if err != nil {
			return nil, err
		}
		for k, v := range targets.DerivedLabels(f) {
			if _, have := derived[k]; !have {
				derived[k] = v
			}
		}
		break
	}
	return derived, nil
}

// targetError is APIError for a failure on the named target.
func targetError(name string, err error) *v1alpha1.Error {
	e := APIError(err)
	if e.Target == "" {
		c := *e
		c.Target = name
		e = &c
	}
	return e
}

// pass collects what one pass learns until it is recorded.
type pass struct {
	e      *Engine
	target targets.Target
	rec    store.Pass
	start  time.Time
	result v1alpha1.DiscoverResult
	// addedList are the paths and patterns of the files the target adds
	// (addedPaths), set when the pass observes its objects.
	addedList []string
	// gapsExpected is set once the script ran as the login user on a
	// target whose privilege is user: privilege gaps are then not read by
	// design.
	gapsExpected bool
	// sess is the pass's session once it is open; dnf the history read on
	// a host of the RHEL family; skew the host's clock less the engine's,
	// as the inventory's header measured it (attribution.go).
	sess connector.Session
	dnf  *dnfhistory.History
	skew time.Duration

	// What a revert needs from the pass it plans against: the target as
	// it was connected, the whole observation, and the SHA-256 of each
	// regular file as the pass read it (lowercase hexadecimal, by path).
	// The digests stay in memory, never in the store.
	ct       connector.Target
	observed *observation
	doc      *discovery.Document
	sums     map[string]string
	// own lists the objects ("Kind/identity") that Lemano itself changed
	// since the latest generation: a revert, or a trial the host undid.
	// Their changes are not attributed.
	own map[string]bool
	// outside is the run of another tool the pass is taken around, if
	// any (outside.go).
	outside *v1alpha1.OutsideRun
	// fullPackageCheck asks for the package manager's full check;
	// fastOnly keeps it out of the pass; pkg is the check the pass runs
	// (pkgfiles.go).
	fullPackageCheck, fastOnly bool
	pkg                        *packageCheck
	// firstCheck is what the target's first full package check found in
	// this pass (firstcheck.go).
	firstCheck *store.FirstPackageCheck
	// cutKinds are the kinds and contentNotRead the files whose content
	// the pass time limit left unread (inventory.go, objects.go).
	cutKinds       []string
	contentNotRead int
	// deferred is the inventory's File step when its full package check
	// runs after the content is fetched (deferred.go); fetched holds the
	// content fetched before it, by keyed hash.
	deferred      *deferredCheck
	fetched       map[crypto.KeyedHash]map[string]any
	prefetchStats v1alpha1.ContentStats
}

// addError records something the pass could not read or do. A privilege
// gap of a fact or a kind is marked expected when the target runs without
// root on purpose.
func (p *pass) addError(kind, scope, message string) {
	e := discovery.Error{Kind: kind, Scope: scope, Message: message,
		Expected: p.gapsExpected && discovery.PermissionDenied(message) && p.readsFor(kind)}
	discovery.Classify(&e, p.accept())
	p.rec.Errors = append(p.rec.Errors, passError(e))
}

// accept is what the target file accepts as not read.
func (p *pass) accept() []discovery.Accept {
	out := make([]discovery.Accept, len(p.target.Discovery.AcceptNotRead))
	for i, a := range p.target.Discovery.AcceptNotRead {
		out[i] = discovery.Accept{Reason: a.Reason, Paths: a.Paths}
	}
	return out
}

// passError is the stored form of an error of the pass.
func passError(e discovery.Error) store.PassError {
	return store.PassError{Kind: e.Kind, Scope: e.Scope, Message: e.Message, Expected: e.Expected,
		Reason: e.Reason, Accepted: e.Accepted}
}

// readsFor reports whether kind names something the pass reads on the
// host, a fact or an object kind, rather than the stream, the script or
// the connection.
func (p *pass) readsFor(kind string) bool {
	if kind == discovery.FactsKind || kind == discovery.EvidenceKind {
		return true
	}
	_, ok := p.e.kinds.Get(kind)
	return ok
}

// unexpectedErrors counts the recorded errors that are neither expected
// privilege gaps nor accepted.
func (p *pass) unexpectedErrors() int {
	n := 0
	for _, e := range p.rec.Errors {
		if !e.Expected && !e.Accepted {
			n++
		}
	}
	return n
}

// sudo is how the target's scripts are run: under sudo -n when it is
// permitted, unless the target is run without sudo on purpose.
func (p *pass) sudo() connector.SudoMode {
	if p.target.Connector.Privilege == targets.PrivilegeUser {
		return connector.SudoNever
	}
	return connector.SudoIfPermitted
}

// discoverOne runs one pass on one target and records it. It never
// panics on a target's behaviour and always returns a result.
func (e *Engine) discoverOne(ctx context.Context, run string, conn connector.Connector, t targets.Target, opts passOptions) v1alpha1.DiscoverResult {
	name := t.Name
	lk, err := e.locker.Acquire(ctx, name, "discover")
	if err != nil {
		e.log.Warn("target locked", "target", name, "error", err)
		return v1alpha1.DiscoverResult{Target: name, Error: targetError(name, err)}
	}
	defer e.release(ctx, name, lk)
	return e.passLocked(ctx, run, conn, t, opts).result
}

// passOptions are what a pass is taken for.
type passOptions struct {
	// own names the objects Lemano changed since the latest generation,
	// whose changes are not attributed.
	own map[string]bool
	// outside is the run of another tool the pass is taken around.
	outside *v1alpha1.OutsideRun
	// full asks for the package manager's full check; fastOnly keeps it
	// out of the pass even when it is due (a pass a revert takes).
	full, fastOnly bool
}

// passLocked runs one pass on a target whose lock the caller holds,
// records it, and returns it. A trial that ended without being confirmed
// is settled from what the pass read.
func (e *Engine) passLocked(ctx context.Context, run string, conn connector.Connector, t targets.Target, opts passOptions) *pass {
	name := t.Name
	own, outside := opts.own, opts.outside
	p := &pass{
		e:                e,
		target:           t,
		start:            e.now(),
		rec:              store.Pass{ID: newID("pass"), Target: name, Run: run},
		own:              own,
		fullPackageCheck: opts.full && outside == nil,
		fastOnly:         opts.fastOnly,
	}
	if outside != nil {
		p.outside = outside
		p.rec.OutsideRun, p.rec.OutsidePhase = outside.ID, store.OutsidePhase(outside.Phase)
		p.rec.OutsideTool, p.rec.OutsideTitle, p.rec.OutsideUnit, p.rec.OutsideBy = outside.Tool, outside.Title, outside.Unit, e.actor
		p.rec.OutsideOutcome = outside.Outcome
	}
	p.rec.StartedAt = p.start
	p.result = v1alpha1.DiscoverResult{Target: name, PassID: p.rec.ID}
	log := e.log.With("target", name, "pass", p.rec.ID)

	trial, err := e.expiredTrial(ctx, name)
	if err == nil && trial != nil {
		if p.own == nil {
			p.own = map[string]bool{}
		}
		for _, c := range trial.Changes {
			p.own[c.ID] = true
		}
	}
	if err == nil {
		err = p.run(ctx, conn, log)
	}
	if err == nil && trial != nil && p.observed != nil {
		err = e.settleTrial(ctx, p, trial)
	}
	if err != nil {
		p.result.Error = targetError(name, err)
	}
	p.result.Result = v1alpha1.PassResult(p.rec.Result)
	p.result.Rebooted = p.rec.Rebooted
	p.result.Privilege = string(p.rec.Privilege)
	if p.rec.PackageCheck != "" && p.pkg != nil {
		pc := &v1alpha1.PackageCheck{Mode: string(p.rec.PackageCheck)}
		if !p.pkg.prevFull.IsZero() {
			last := p.pkg.prevFull.UTC()
			pc.LastFull = &last
		}
		p.result.PackageCheck = pc
	}
	p.result.Generation = p.rec.Generation
	p.result.Errors = apiPassErrors(p.rec.Errors)
	attrs := []any{"result", p.rec.Result, "privilege", p.rec.Privilege, "rebooted", p.rec.Rebooted, "duration", p.rec.Duration}
	if p.rec.Generation != nil {
		attrs = append(attrs, "generation", *p.rec.Generation)
	}
	if p.result.Error != nil {
		attrs = append(attrs, "error", p.result.Error.Message)
	}
	log.Info("pass recorded", attrs...)
	return p
}

// run carries out the pass and records it. The returned error is the
// target's failure, for the result; the pass is recorded either way,
// unless the store itself fails.
func (p *pass) run(ctx context.Context, conn connector.Connector, log *slog.Logger) error {
	e := p.e
	name := p.target.Name
	st, err := e.store.Target(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		st = store.Target{Name: name}
	case err != nil:
		return err
	}
	ct, connection, resolveErr := e.resolve(ctx, p.target.ToConnector())
	stored := apiTarget(p.target)
	if connection != nil {
		p.result.Connection = connection
		stored.Status = &v1alpha1.TargetStatus{Connection: connection}
	}
	spec, err := jsonOf(stored)
	if err != nil {
		return err
	}
	st.Spec = spec
	if err := e.store.PutTarget(ctx, st); err != nil {
		return err
	}

	p.ct = ct
	var sess connector.Session
	if err = resolveErr; err == nil {
		log.Debug("connecting", "address", ct.Address(), "jumps", len(ct.Jumps))
		sess, err = conn.Open(ctx, ct)
	}
	if err != nil {
		p.rec.Result = store.PassUnreachable
		if ctx.Err() != nil {
			// Interrupted before the host answered: not a sign that the
			// host is unreachable.
			p.rec.Result = store.PassPartial
		}
		p.addError("connector", "connect", err.Error())
		var changed *connector.ChangedHostKeyError
		if errors.As(err, &changed) {
			var jump string
			var jerr *connector.JumpHostError
			if errors.As(err, &jerr) {
				jump = jerr.Address
			}
			if cerr := p.markHostKeyChanged(ctx, &st, changed.Presented.Fingerprint, jump); cerr != nil {
				return errors.Join(err, cerr)
			}
			log.Warn("host key changed: the pass was refused", "presented", changed.Presented.Fingerprint, "jump", jump)
		}
		return errors.Join(err, p.record(ctx, nil))
	}
	// The target presented the pinned key: a changed key reported earlier
	// has been re-pinned or put back.
	if err := e.clearCondition(ctx, &st, v1alpha1.ConditionHostKeyChanged); err != nil {
		return err
	}
	defer func() {
		if perr := p.notePasswords(ctx, &st, sess); perr != nil {
			log.Error("record the passwords used", "error", perr)
		}
		if cerr := sess.Close(); cerr != nil {
			log.Debug("close session", "error", cerr)
		}
	}()
	p.sess = sess
	hk := sess.HostKey()
	p.result.HostKey = apiHostKey(hk)
	if hk.NewlyPinned {
		log.Warn("host key pinned on first contact", "fingerprint", hk.Fingerprint)
	}

	steps := make([]discovery.Step, 0, len(e.kinds.All()))
	for _, k := range e.kinds.All() {
		steps = append(steps, discovery.Step{Kind: k.Name, Script: k.ReadScript})
	}
	timeouts := p.target.Connector.Timeouts.WithDefaults()
	if _, ok := e.kinds.Get(discovery.ContentKind); ok {
		if p.pkg, err = p.planPackageCheck(ctx, sess); err != nil {
			return err
		}
		p.rec.PackageCheck = p.pkg.mode
		if p.pkg.off {
			p.rec.PackageCheck = store.PackageCheckOff
		}
	}
	checkMode, checkPaths := p.pkg.inventoryEnv()
	inv := discovery.InventoryOptions{
		PassID:              p.rec.ID,
		Helpers:             e.kinds.Helpers(),
		Steps:               steps,
		StepTimeout:         timeouts.Command,
		IncludePaths:        p.target.Discovery.IncludePaths,
		ExcludePaths:        p.target.Discovery.ExcludePaths,
		UserNames:           p.target.Discovery.UserFiles.Users,
		UserPaths:           p.target.Discovery.UserFiles.RelativePaths(),
		PackageCheck:        checkMode,
		PackageCheckPaths:   checkPaths,
		PackageCheckTimeout: fullCheckBudget(timeouts),
	}
	if _, ok := e.kinds.Get(checkoutKind); ok {
		lines, err := p.checkoutInput(ctx)
		if err != nil {
			return err
		}
		inv.Inputs = map[string][]string{checkoutKind: lines}
	}
	// Each step has its own time limit inside its script; the scripts as
	// a whole are bounded by the pass.
	stream, res, runErr, err := p.runInventory(ctx, sess, inv, timeouts.Pass, log)
	if err != nil {
		return err
	}
	if runErr == nil && p.deferred != nil {
		// What the inventory read is in; its content is fetched before
		// the full package check, which then has the time that is left.
		p.prefetch(ctx, sess, p.buildDoc(ctx, stream, res, hk.Fingerprint))
		stream = p.runDeferredCheck(ctx, sess, inv, timeouts, log)
	}
	out := bytes.NewBuffer(stream)
	if runErr != nil {
		// Timed out, interrupted or cut: what was read is not a whole
		// observation, so no generation is written from it.
		p.rec.Result = store.PassPartial
		p.addError("connector", "run", runErr.Error())
		log.Warn("script did not finish", "error", runErr)
		return p.record(ctx, nil)
	}
	p.rec.Privilege = store.PassPrivilege(res.Privilege)
	// Only a script that ran as the login user on purpose has expected
	// gaps; a login that is root itself has none to expect.
	p.gapsExpected = p.target.Connector.Privilege == targets.PrivilegeUser && res.Privilege == connector.PrivilegeUser
	log.Debug("script finished", "exit", res.ExitStatus, "stdout_bytes", out.Len(), "stderr_bytes", len(res.Stderr))

	doc, err := discovery.Build(ctx, out, p.buildInput(res, hk.Fingerprint))
	if err != nil {
		p.rec.Result = store.PassPartial
		p.addError("wire", "stream", err.Error())
		return p.record(ctx, nil)
	}
	for _, de := range doc.Errors {
		p.rec.Errors = append(p.rec.Errors, passError(de))
	}
	p.skew = doc.StartedAt.Sub(p.start.Truncate(time.Second))
	p.rec.BootAppID = doc.Facts.BootAppID
	p.rec.UptimeSeconds = doc.Facts.UptimeSeconds
	whole := true
	for _, de := range doc.Errors {
		if de.Kind == "wire" {
			whole = false
		}
	}
	if res.ExitStatus != 0 || res.ExitSignal != "" {
		whole = false
		p.addError("connector", "run", "the script exited with status "+strconv.Itoa(res.ExitStatus)+signalNote(res.ExitSignal))
	}
	if err := validateDocument(doc); err != nil {
		whole = false
		p.addError("wire", "document", err.Error())
	}

	if err := p.detectReboot(ctx, doc.Facts.BootAppID); err != nil {
		return err
	}
	if doc.Coverage != nil {
		p.rec.KindsFailed = slices.Clone(doc.Coverage.KindsFailed)
	}
	p.result.Coverage = apiCoverage(doc.Coverage, nil)
	if !whole {
		p.rec.Result = store.PassPartial
		return p.record(ctx, nil)
	}
	latest, err := e.latestGeneration(ctx, name)
	if err != nil {
		return err
	}
	before := p.unexpectedErrors()
	p.dnf = p.readDnfHistory(ctx, sess, doc)
	obs, whole, err := p.observe(ctx, sess, doc, latest)
	if err != nil {
		return err
	}
	if p.unexpectedErrors() > before {
		// Some file content could not be read, and not because it needs
		// root: the pass read part of the target.
		doc.Result = discovery.ResultPartial
	}
	if !whole {
		p.rec.Result = store.PassPartial
		return p.record(ctx, nil)
	}
	if obs.content.Files > 0 {
		c := obs.content
		p.result.Content = &c
	}
	if latest == nil {
		p.result.UsersNotRead = p.usersNotRead(doc)
	}
	if len(p.cutKinds) > 0 || p.contentNotRead > 0 {
		p.result.TimeLimit = &v1alpha1.PassTimeLimit{
			Limit:        timeouts.Pass.String(),
			Setting:      "spec.timeouts.pass",
			KindsNotRead: slices.Sorted(slices.Values(p.cutKinds)),
			KindsRead:    len(e.kinds.Names()) - len(p.cutKinds),
			FilesRead:    obs.content.Files,
			FilesNotRead: p.contentNotRead,
			CPUs:         doc.Facts.CPUs,
			LoadAverage:  doc.Facts.LoadAverage,
			CPULimit:     doc.Facts.CPULimit,
		}
		log.Warn("the pass time limit ran out: what was read is kept", "limit", timeouts.Pass,
			"kinds_not_read", len(p.cutKinds), "files_not_read", p.contentNotRead)
	}
	p.result.Coverage = apiCoverage(doc.Coverage, obs.objects)
	if p.result.Coverage != nil {
		p.result.Coverage.SourcesNotRead = apiNotRead(obs.notRead)
	}
	p.result.Volatile = apiVolatile(doc.Facts, obs.volatile)
	if err := p.decide(ctx, st, doc, obs); err != nil {
		return err
	}
	if err := p.keepPackageFiles(ctx, p.pkg, doc); err != nil {
		return err
	}
	if err := p.keepCheckoutFiles(ctx, doc); err != nil {
		return err
	}
	// The pass read the whole target and recorded it: what it observed is
	// the live state a revert plans against.
	p.observed, p.doc = obs, doc
	return nil
}

// latestGeneration returns a target's latest generation, or nil when it
// has none.
func (e *Engine) latestGeneration(ctx context.Context, name string) (*store.Generation, error) {
	g, err := e.store.LatestGeneration(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func signalNote(sig string) string {
	if sig == "" {
		return ""
	}
	return " (signal " + sig + ")"
}

// detectReboot marks the pass rebooted when the boot identity differs
// from the last one recorded for the target.
func (p *pass) detectReboot(ctx context.Context, boot string) error {
	if boot == "" {
		return nil
	}
	passes, err := p.e.store.Passes(ctx, p.target.Name, time.Time{})
	if err != nil {
		return err
	}
	for i := len(passes) - 1; i >= 0; i-- {
		if prev := passes[i].BootAppID; prev != "" {
			p.rec.Rebooted = prev != boot
			return nil
		}
	}
	return nil
}

// decide compares a whole observation with the target's identity and its
// latest generation, and records the pass, with a generation when
// something counted changed.
func (p *pass) decide(ctx context.Context, st store.Target, doc *discovery.Document, obs *observation) error {
	e := p.e
	name := p.target.Name
	conds, err := readConditions(st)
	if err != nil {
		return err
	}
	facts := doc.Facts
	if doc.Result == discovery.ResultPartial {
		p.rec.Result = store.PassPartial
	}

	// Identity: the machine identity the target was first seen with,
	// unless the operator confirmed a new one.
	if st.MachineAppID != "" && facts.MachineAppID != "" && facts.MachineAppID != st.MachineAppID {
		c, had := findCondition(conds, v1alpha1.ConditionIdentityChanged)
		if !had || c.Observed != facts.MachineAppID {
			conds = setCondition(conds, condition{
				Type:               v1alpha1.ConditionIdentityChanged,
				Status:             "True",
				Reason:             "MachineAppIdChanged",
				Message:            "the machine identity changed (reinstalled or replaced?); confirm with: lemano target confirm-identity " + name,
				LastTransitionTime: e.now().UTC(),
				Observed:           facts.MachineAppID,
			})
		}
		if st.Conditions, err = writeConditions(conds); err != nil {
			return err
		}
		if err := e.store.PutTarget(ctx, st); err != nil {
			return err
		}
		if p.rec.Result == "" {
			p.rec.Result = store.PassChanged
		}
		p.addError("fact", discovery.FactMachineAppID, "the machine identity changed; no generation is written until it is confirmed")
		p.result.Changed = []string{discovery.FactMachineAppID}
		return errors.Join(&identityChangedError{target: name}, p.record(ctx, nil))
	}
	if _, had := findCondition(conds, v1alpha1.ConditionIdentityChanged); had {
		// The target is back to the identity it is known by.
		conds = removeCondition(conds, v1alpha1.ConditionIdentityChanged)
	}
	if p.rec.Privilege == store.PrivilegeRoot {
		// Only root can see the trial folders: without it, nothing is
		// known either way.
		conds = unfinishedTrialCondition(conds, facts.UnfinishedTrials, facts.FailedUndos, name, e.now())
	}

	latest, prev, hasGen, err := e.latestFacts(ctx, name)
	if err != nil {
		return err
	}
	keepMemorySize(prev, &facts)
	changes, err := diffFacts(prev, facts)
	if err != nil {
		return err
	}
	if st.MachineAppID == "" {
		st.MachineAppID = facts.MachineAppID
	}
	if st.UID == "" {
		// The target's first discovery starts its first life.
		st.UID = newUID()
	}
	st.HostKeySHA256 = facts.HostKeySHA256
	if st.Conditions, err = writeConditions(conds); err != nil {
		return err
	}
	if err := e.store.PutTarget(ctx, st); err != nil {
		return err
	}

	// A confirmed new identity starts a new life, which its first
	// generation records even if no fact had changed.
	newLife := hasGen && latest.TargetUID != st.UID
	var (
		objDiff v1alpha1.ObjectDiff
		kinds   []v1alpha1.KindChange
	)
	if hasGen {
		// The objects of a kind read in only one of the two are not listed
		// as added or removed: the kind change says so instead. It counts
		// as a change, since the generation records which kinds were read.
		//
		// A record that only a new version of its kind wrote again is not
		// a change of the object either, but it is a change of the
		// generation: the records differ, so one is written.
		objDiff, kinds, err = e.diffObjectMaps(ctx, latest.Objects, obs.objects,
			generationKindStates(*latest), coverageKindStates(obs.coverage))
		if err != nil {
			return err
		}
	}
	// What the target's first full package check found is its starting
	// point, not changes: kept apart, never attributed.
	first, err := p.firstPackageFindings(ctx, doc, latest, obs.objects)
	if err != nil {
		return err
	}
	if first != nil {
		applyFirstCheck(&objDiff, first, obs.objects)
	}
	objectsChanged := len(objDiff.Added)+len(objDiff.Removed)+len(objDiff.Changed)+len(objDiff.KindUpdated)+len(kinds)+firstCheckCount(objDiff) > 0
	// A source that could not be read, or can be read again, counts as a
	// change too: the generation records which objects were not read.
	if hasGen && !sameNotRead(latestNotRead(latest), obs.notRead) {
		objectsChanged = true
	}
	if hasGen && len(changes) == 0 && !objectsChanged && !newLife {
		if p.rec.Result == "" {
			p.rec.Result = store.PassUnchanged
		}
		return p.record(ctx, nil)
	}
	if hasGen {
		p.result.Changed = changedNames(changes)
		p.result.Objects = &objDiff
		p.result.Kinds = kinds
	}
	if p.rec.Result == "" {
		p.rec.Result = store.PassChanged
	}
	recorded, err := recordedFacts(facts)
	if err != nil {
		return err
	}
	status := store.StatusComplete
	if doc.Result == discovery.ResultPartial {
		status = store.StatusPartial
	}
	finished := p.start
	if doc.FinishedAt != nil {
		finished = *doc.FinishedAt
	}
	g := store.Generation{
		Target:    name,
		TargetUID: st.UID,
		CreatedAt: e.now(),
		Engine:    store.Engine{Version: e.version},
		Trigger:   store.Trigger{Type: store.TriggerDiscover, Run: p.rec.Run, Via: e.via},
		Status:    status,
		Observation: &store.Observation{
			PassID:     doc.PassID,
			StartedAt:  doc.StartedAt,
			FinishedAt: finished,
			Facts:      recorded,
		},
		Objects: obs.objects,
	}
	if obs.coverage != nil {
		g.Observation.KindsRead = obs.coverage.KindsRead
		g.Observation.KindsFailed = obs.coverage.KindsFailed
		g.Observation.KindsSkipped = obs.coverage.KindsSkipped
		g.Observation.KindsUnsupported = obs.coverage.KindsUnsupported
	}
	g.Observation.NotRead = obs.notRead
	g.Observation.FirstPackageCheck = first
	if e.actor != "" {
		g.Trigger.Actor = &store.Actor{Kind: "user", ID: e.actor}
	}
	if p.outside != nil && p.outside.Phase == v1alpha1.RunAfter {
		g.Trigger.Type = store.TriggerRun
		g.Trigger.Outside = &store.OutsideRun{
			Tool: p.outside.Tool, ID: p.outside.ID, Title: p.outside.Title, Unit: p.outside.Unit, Meta: maps.Clone(p.outside.Meta), Outcome: p.outside.Outcome,
		}
	}
	if hasGen && !newLife {
		if g.Attribution, err = p.attribute(ctx, latest, withoutOwn(objDiff, p.own), obs.objects); err != nil {
			return err
		}
		if g.Attribution, err = p.attributeToRun(ctx, g.Attribution, withoutOwn(objDiff, p.own)); err != nil {
			return err
		}
		if p.outside != nil && p.outside.Phase == v1alpha1.RunAfter {
			// What was attributed to the run and what its hints named, for
			// the caller to say; computed from the attributions just made.
			if p.result.Attribution, err = attributionCounts(g); err != nil {
				return err
			}
		}
	}
	return p.record(ctx, &g)
}

// withoutOwn returns d without the objects of own, the changes Lemano
// made itself, which need no attribution.
func withoutOwn(d v1alpha1.ObjectDiff, own map[string]bool) v1alpha1.ObjectDiff {
	if len(own) == 0 {
		return d
	}
	keep := func(ids []string) []string {
		var out []string
		for _, id := range ids {
			if !own[id] {
				out = append(out, id)
			}
		}
		return out
	}
	d.Added, d.Removed, d.Changed = keep(d.Added), keep(d.Removed), keep(d.Changed)
	return d
}

// sortPassErrors puts a pass's errors in an order that does not depend on
// the order the host's directories were read in: by kind, scope, message.
func sortPassErrors(errs []store.PassError) {
	slices.SortStableFunc(errs, func(a, b store.PassError) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Scope, b.Scope), cmp.Compare(a.Message, b.Message))
	})
}

// record writes the pass, with the generation g when there is one, and
// fills in the result. It uses a context that is not cancelled, so an
// interrupted pass is still logged.
func (p *pass) record(ctx context.Context, g *store.Generation) error {
	ctx = context.WithoutCancel(ctx)
	p.rec.Duration = p.e.now().Sub(p.start)
	sortPassErrors(p.rec.Errors)
	if g == nil {
		if err := p.e.store.RecordPass(ctx, p.rec); err != nil {
			return fmt.Errorf("record pass %s: %w", p.rec.ID, err)
		}
		return nil
	}
	written, err := p.e.store.AppendGeneration(ctx, *g, &p.rec)
	if errors.Is(err, canonical.ErrTooLarge) {
		// A generation holds one line per object; past the longest
		// document the store accepts (canonical.MaxInputBytes) it cannot
		// be written. The pass is still recorded, partial, with the
		// reason, so history shows the target was read.
		msg := fmt.Sprintf("the generation of %d objects is larger than %d MiB, the most a generation can hold: not written; exclude paths with many files (spec.discovery.excludePaths)",
			len(g.Objects), canonical.MaxInputBytes>>20)
		p.rec.Result = store.PassPartial
		p.addError("engine", "generation", msg)
		if err := p.e.store.RecordPass(ctx, p.rec); err != nil {
			return fmt.Errorf("record pass %s: %w", p.rec.ID, err)
		}
		return fmt.Errorf("record pass %s: %s", p.rec.ID, msg)
	}
	if err != nil {
		return fmt.Errorf("record pass %s: %w", p.rec.ID, err)
	}
	seq := written.Seq
	p.rec.Generation = &seq
	return nil
}

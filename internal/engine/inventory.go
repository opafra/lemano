// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
)

// slowFirst are the kinds whose steps usually take longest: they start
// first, so that the others run beside them rather than after them.
var slowFirst = []string{discovery.ContentKind, "Checkout", "Package"}

// inventoryRun is one script of the inventory: the facts step or one
// kind's step.
type inventoryRun struct {
	kind   string
	script []byte
	out    bytes.Buffer
	res    connector.Result
	err    error
	took   time.Duration
	// cut is a kind's script the pass time limit stopped: its stream is
	// replaced by one that says so (keepRead).
	cut bool
	// cutKinds are the kinds a single script did not finish.
	cutKinds []string
}

// runInventory runs the pass's inventory and returns its record stream.
// When the session runs several scripts at once, the facts step and each
// kind's step run in scripts of their own, at most as many at a time as
// the session allows, and their streams are merged in the order one
// script would have printed them; otherwise one script reads them all,
// one after another. Each step keeps its own time limit and its own
// errors either way. err is a script that could not be built; runErr a
// script that did not finish.
func (p *pass) runInventory(ctx context.Context, sess connector.Session, o discovery.InventoryOptions, timeout time.Duration, log *slog.Logger) (out []byte, res connector.Result, runErr, err error) {
	n := 1
	if cs, ok := sess.(connector.ConcurrentSession); ok && len(o.Steps) > 0 {
		if n, runErr = cs.Concurrency(ctx, p.sudo()); runErr != nil {
			return nil, connector.Result{}, runErr, nil
		}
	}
	deferCheck := n > 1 && (o.PackageCheck == "" || o.PackageCheck == "full") &&
		slices.ContainsFunc(o.Steps, func(s discovery.Step) bool { return s.Kind == discovery.ContentKind })
	if deferCheck {
		// The full package check runs after the content phase
		// (runDeferredCheck): the File step reads without it.
		o.PackageCheck = "off"
	}
	runs, err := inventoryRuns(o, n > 1)
	if err != nil {
		return nil, connector.Result{}, nil, err
	}
	runScripts(ctx, sess, runs, n, p.sudo(), timeout)
	keepRead(runs)
	if len(runs) == 1 && n == 1 && p.sudo() != connector.SudoNever {
		// One script at a time is the sudo password's way: it runs as
		// root.
		keepReadOne(runs[0], o, connector.PrivilegeRoot)
	}

	streams := make([][]byte, len(runs))
	var errs []error
	for i, r := range runs {
		streams[i] = r.out.Bytes()
		if r.cut && r.kind != "" {
			p.cutKinds = append(p.cutKinds, r.kind)
		}
		p.cutKinds = append(p.cutKinds, r.cutKinds...)
		if r.kind != "" {
			if p.rec.StepTimes == nil {
				p.rec.StepTimes = map[string]time.Duration{}
			}
			p.rec.StepTimes[r.kind] = r.took
			log.Debug("step finished", "kind", r.kind, "duration", r.took.Round(time.Millisecond), "exit", r.res.ExitStatus)
		}
		if r.err != nil {
			errs = append(errs, r.err)
		}
	}
	if len(errs) > 0 {
		return nil, connector.Result{}, errors.Join(errs...), nil
	}
	res = runs[0].res
	for _, r := range runs[1:] {
		if res.ExitStatus == 0 && res.ExitSignal == "" {
			res.ExitStatus, res.ExitSignal = r.res.ExitStatus, r.res.ExitSignal
		}
		res.Stderr = append(res.Stderr, r.res.Stderr...)
	}
	if len(runs) == 1 {
		return streams[0], res, nil, nil
	}
	if deferCheck {
		for i, r := range runs {
			if r.kind == discovery.ContentKind && !r.cut {
				p.deferred = &deferredCheck{index: i, streams: streams, deadline: p.start.Add(timeout)}
			}
		}
	}
	return discovery.MergeStreams(streams), res, nil, nil
}

// inventoryRuns builds the inventory's scripts: one reading everything,
// or, split, one for the facts and one per kind.
func inventoryRuns(o discovery.InventoryOptions, split bool) ([]*inventoryRun, error) {
	if !split {
		script, err := discovery.InventoryScript(o)
		if err != nil {
			return nil, err
		}
		return []*inventoryRun{{script: script}}, nil
	}
	facts := o
	facts.Steps = nil
	script, err := discovery.InventoryScript(facts)
	if err != nil {
		return nil, err
	}
	runs := []*inventoryRun{{kind: discovery.FactsKind, script: script}}
	for _, s := range o.Steps {
		one := o
		one.Steps, one.NoFacts = []discovery.Step{s}, true
		script, err := discovery.InventoryScript(one)
		if err != nil {
			return nil, err
		}
		runs = append(runs, &inventoryRun{kind: s.Kind, script: script})
	}
	return runs, nil
}

// runScripts runs each script on sess, at most n at a time, the slowest
// kinds first. The first that does not finish stops the others: the
// inventory is not whole either way.
func runScripts(ctx context.Context, sess connector.Session, runs []*inventoryRun, n int, sudo connector.SudoMode, timeout time.Duration) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	order := slices.Clone(runs)
	slices.SortStableFunc(order, func(a, b *inventoryRun) int {
		return rank(a.kind) - rank(b.kind)
	})
	jobs := make(chan *inventoryRun)
	var wg sync.WaitGroup
	for range max(1, min(n, len(order))) {
		wg.Go(func() {
			for r := range jobs {
				start := time.Now()
				r.res, r.err = sess.Run(ctx, connector.Request{Script: r.script, Sudo: sudo, Stdout: &r.out, Timeout: timeout})
				r.took = time.Since(start)
				// The pass time limit stops every script on its own: the
				// others keep what they read until then.
				if r.err != nil && !passTimedOut(r.err) {
					cancel()
				}
			}
		})
	}
	for _, r := range order {
		jobs <- r
	}
	close(jobs)
	wg.Wait()
}

// rank orders the slow kinds first, in slowFirst's order, then the rest
// as they were.
func rank(kind string) int {
	if i := slices.Index(slowFirst, kind); i >= 0 {
		return i
	}
	return len(slowFirst)
}

// passTimedOut reports whether err is the pass's own time limit.
func passTimedOut(err error) bool {
	var te *connector.TimeoutError
	return errors.As(err, &te) && te.Phase == connector.PhasePass
}

// keepRead keeps what the inventory read when the pass time limit
// stopped some kinds' scripts after the facts were read: each stopped
// script's stream is replaced by one holding a single error for its whole
// kind, so the kind counts as not read and keeps its objects of the
// latest generation, while the kinds that finished are recorded. Any
// other failure, or the facts not read, leaves the runs as they are.
func keepRead(runs []*inventoryRun) {
	if len(runs) < 2 || runs[0].kind != discovery.FactsKind || runs[0].err != nil {
		return
	}
	header, ended, ok := streamEnds(runs[0].out.Bytes())
	if !ok {
		return
	}
	cut := false
	for _, r := range runs[1:] {
		if r.err == nil {
			continue
		}
		if !passTimedOut(r.err) {
			return
		}
		cut = true
	}
	if !cut {
		return
	}
	for _, r := range runs[1:] {
		if r.err == nil {
			continue
		}
		r.out.Reset()
		r.out.WriteString(header + "\n")
		r.out.WriteString("E\t" + r.kind + "\t\t" + base64.StdEncoding.EncodeToString([]byte(discovery.MessagePassTimeLimit)) + "\n")
		r.out.WriteString("Z\tH=1,E=1\t" + ended + "\n")
		r.err, r.cut = nil, true
		r.res = connector.Result{}
	}
}

// streamEnds returns the header line of a whole record stream and the end
// time its footer gives.
func streamEnds(s []byte) (header, ended string, ok bool) {
	lines := strings.Split(strings.TrimSuffix(string(s), "\n"), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "H\t") {
		return "", "", false
	}
	f := strings.Split(lines[len(lines)-1], "\t")
	if len(f) != 3 || f[0] != "Z" {
		return "", "", false
	}
	return lines[0], f[2], true
}

// keepReadOne is keepRead for an inventory read by one script, whose
// steps print their records one after the other in the script's order:
// every step before the one that printed last finished, and that one and
// those after it are not read. The facts must have finished.
func keepReadOne(r *inventoryRun, o discovery.InventoryOptions, priv connector.Privilege) {
	if r.err == nil || !passTimedOut(r.err) {
		return
	}
	steps := []string{discovery.FactsKind}
	for _, s := range o.Steps {
		steps = append(steps, s.Kind)
	}
	lines := strings.Split(strings.TrimSuffix(r.out.String(), "\n"), "\n")
	if len(lines) < 1 || !strings.HasPrefix(lines[0], "H\t") {
		return
	}
	// stepOf is the step a record belongs to, or -1 for a record that
	// names no kind.
	stepOf := func(l string) int {
		f := strings.SplitN(l, "\t", 3)
		switch {
		case f[0] == "F":
			return 0
		case (f[0] == "O" || f[0] == "E") && len(f) > 1:
			if i := slices.Index(steps, f[1]); i > 0 {
				return i
			}
			if f[1] == discovery.FactsKind {
				return 0
			}
		}
		return -1
	}
	last, first := 0, len(lines)
	for i, l := range lines[1:] {
		if s := stepOf(l); s > last {
			last, first = s, i+1
		}
	}
	if last == 0 {
		return
	}
	var b strings.Builder
	counts := map[byte]int{}
	for _, l := range lines[:first] {
		if l == "" || strings.HasPrefix(l, "Z\t") {
			continue
		}
		b.WriteString(l + "\n")
		counts[l[0]]++
	}
	msg := base64.StdEncoding.EncodeToString([]byte(discovery.MessagePassTimeLimit))
	cut := steps[last:]
	for _, k := range cut {
		b.WriteString("E\t" + k + "\t\t" + msg + "\n")
		counts['E']++
	}
	footer := "Z\tH=1"
	for _, t := range []byte("CEFO") {
		if counts[t] > 0 {
			footer += "," + string(t) + "=" + strconv.Itoa(counts[t])
		}
	}
	b.WriteString(footer + "\t" + time.Now().UTC().Format("2006-01-02T15:04:05Z") + "\n")
	r.out.Reset()
	r.out.WriteString(b.String())
	r.err, r.res = nil, connector.Result{Privilege: priv}
	r.cut, r.cutKinds = true, cut
}

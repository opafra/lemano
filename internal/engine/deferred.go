// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/targets"
)

// minDeferredCheck is the least time left in the pass for which the full
// package check is started after the content phase.
const minDeferredCheck = 5 * time.Second

// deferredCheck is the File step of a split inventory whose full package
// check was left out, to run after the content phase: a slow check must
// not hold up the rest of the pass.
type deferredCheck struct {
	// index is the File step's stream in streams, the inventory's streams
	// as runInventory merged them.
	index   int
	streams [][]byte
	// deadline is when the pass's time limit runs out.
	deadline time.Time
}

// buildInput is what the pass's discovery document is built from.
func (p *pass) buildInput(res connector.Result, fingerprint string) discovery.Input {
	e := p.e
	return discovery.Input{
		Target:        p.target.Name,
		PassID:        p.rec.ID,
		Privilege:     discovery.Privilege(res.Privilege),
		HostKeySHA256: fingerprint,
		EndedAt:       e.now(),
		Kinds:         e.kinds,
		Ran:           e.kinds.Names(),
		GapsExpected:  p.target.Connector.Privilege == targets.PrivilegeUser && res.Privilege == connector.PrivilegeUser,
		Accept:        p.accept(),
		Seal:          e.seal,
		Keep:          e.keep,
		KeepData:      []string{checkoutFilesData},
	}
}

// buildDoc builds a document from stream, or returns nil when it cannot.
func (p *pass) buildDoc(ctx context.Context, stream []byte, res connector.Result, fingerprint string) *discovery.Document {
	doc, err := discovery.Build(ctx, bytes.NewReader(stream), p.buildInput(res, fingerprint))
	if err != nil {
		return nil
	}
	return doc
}

// prefetch fetches the content the inventory's files need and keeps it in
// the store and in p.fetched, for the pass's own content phase to reuse.
// What it could not fetch is fetched, and reported, by that phase.
func (p *pass) prefetch(ctx context.Context, sess connector.Session, doc *discovery.Document) {
	if doc == nil {
		return
	}
	latest, err := p.e.latestGeneration(ctx, p.target.Name)
	if err != nil {
		return
	}
	objs := p.prepareFiles(doc.Objects)
	sums := p.sums
	fetch, err := p.planContent(ctx, objs, latest)
	if err != nil || len(fetch) == 0 {
		p.sums = sums
		return
	}
	errs, notRead := len(p.rec.Errors), p.contentNotRead
	_, _ = p.fetchContent(ctx, sess, objs, fetch, &p.prefetchStats)
	p.rec.Errors, p.contentNotRead, p.sums = p.rec.Errors[:errs], notRead, sums
}

// runDeferredCheck runs the File step with its full package check in the
// time the pass has left, and returns the inventory's stream with that
// step's records in place of the first read's. When the check cannot run
// or does not finish, the first read stays, with an error that says the
// check stopped: the package flags of the latest generation are then
// kept, and the next pass runs the check again.
func (p *pass) runDeferredCheck(ctx context.Context, sess connector.Session, inv discovery.InventoryOptions, t connector.Timeouts, log *slog.Logger) []byte {
	d := p.deferred
	streams := d.streams
	left := time.Until(d.deadline) - t.Command
	if left >= minDeferredCheck {
		one := inv
		one.NoFacts = true
		one.Steps = nil
		for _, s := range inv.Steps {
			if s.Kind == discovery.ContentKind {
				one.Steps = append(one.Steps, s)
			}
		}
		one.Inputs = nil
		one.PackageCheck = "full"
		one.PackageCheckTimeout = min(fullCheckBudget(t), left)
		script, err := discovery.InventoryScript(one)
		if err == nil {
			var out bytes.Buffer
			start := time.Now()
			res, runErr := sess.Run(ctx, connector.Request{Script: script, Sudo: p.sudo(), Stdout: &out, Timeout: t.Pass})
			if p.rec.StepTimes != nil {
				p.rec.StepTimes[discovery.ContentKind] += time.Since(start)
			}
			if _, _, whole := streamEnds(out.Bytes()); runErr == nil && whole && res.ExitStatus == 0 {
				streams[d.index] = out.Bytes()
				return discovery.MergeStreams(streams)
			}
			log.Warn("the full package check did not finish in the pass's time", "error", runErr)
		}
	}
	streams[d.index] = withError(streams[d.index], discovery.ContentKind, "verify", discovery.MessagePassTimeLimit)
	return discovery.MergeStreams(streams)
}

// withError adds an error record to a whole stream and counts it in the
// footer.
func withError(stream []byte, kind, scope, message string) []byte {
	lines := strings.Split(strings.TrimSuffix(string(stream), "\n"), "\n")
	last := lines[len(lines)-1]
	f := strings.Split(last, "\t")
	if len(f) != 3 || f[0] != "Z" {
		return stream
	}
	rec := "E\t" + kind + "\t" + base64.StdEncoding.EncodeToString([]byte(scope)) + "\t" + base64.StdEncoding.EncodeToString([]byte(message))
	counts := strings.Split(f[1], ",")
	found := false
	for i, c := range counts {
		if n, ok := strings.CutPrefix(c, "E="); ok {
			v, _ := strconv.Atoi(n)
			counts[i], found = "E="+strconv.Itoa(v+1), true
		}
	}
	if !found {
		counts = append(counts, "E=1")
	}
	lines[len(lines)-1] = rec
	lines = append(lines, "Z\t"+strings.Join(counts, ",")+"\t"+f[2])
	return []byte(strings.Join(lines, "\n") + "\n")
}

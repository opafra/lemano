// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/attribution"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/store"
)

// evidenceLimit bounds each source the evidence script sends: the logs
// of a few days of an ordinary server stay well below it.
const evidenceLimit = 32 << 20

// evidenceMargin is how much earlier than the period the evidence script
// starts reading, so that a record near its start is not cut by the
// host's coarser filter; the engine keeps only what falls in the period.
const evidenceMargin = 5 * time.Minute

// attribute reads the host's logs for the period since the previous pass
// and returns the attribution of each object the pass found added,
// removed or changed, in the generation's stored form. It returns none
// for a first generation, which has no change to attribute, or when no
// earlier pass of the target saw the previous state.
//
// What cannot be read (a log that needs root, on a target that runs
// without it) is an error of the pass, marked expected like any other gap;
// the changes are then attributed from what was read, or unknown. A pass
// is never made partial by attribution: it annotates what the pass saw.
func (p *pass) attribute(ctx context.Context, latest *store.Generation, diff v1alpha1.ObjectDiff, objects map[string]canonical.Digest) ([]json.RawMessage, error) {
	if latest == nil || p.sess == nil || len(diff.Added)+len(diff.Removed)+len(diff.Changed) == 0 {
		return nil, nil
	}
	since, ok, err := p.previousPassStart(ctx)
	if err != nil || !ok {
		return nil, err
	}
	var objs []attribution.Object
	add := func(key string, digests ...canonical.Digest) error {
		kind, id, _ := strings.Cut(key, "/")
		o := attribution.Object{Kind: kind, ID: id}
		for _, d := range digests {
			st, err := p.e.recordStatus(ctx, d)
			if err != nil {
				return err
			}
			o.Statuses = append(o.Statuses, st)
		}
		objs = append(objs, o)
		return nil
	}
	for _, key := range diff.Added {
		if err := add(key, objects[key]); err != nil {
			return nil, err
		}
	}
	for _, key := range diff.Removed {
		if err := add(key, latest.Objects[key]); err != nil {
			return nil, err
		}
	}
	for _, key := range diff.Changed {
		if err := add(key, latest.Objects[key], objects[key]); err != nil {
			return nil, err
		}
	}
	users, err := p.e.users(ctx, objects)
	if err != nil {
		return nil, err
	}

	ev, window, ok := p.readEvidence(ctx, since, users)
	if !ok {
		ev, window = attribution.Events{}, attribution.Window{}
	}
	var keepErr error
	entries := attribution.Attribute(attribution.Input{
		PassID: p.rec.ID, Window: window, Objects: objs, Events: ev, Users: users,
		Seal: func(s string) string { return p.e.seal([]byte(s)) },
		Keep: func(sealed, text string) {
			if keepErr != nil || !commandMayBeShown(text) {
				return
			}
			b := []byte(text)
			defer clear(b)
			keepErr = p.e.keep(ctx, sealed, b)
		},
	})
	if keepErr != nil {
		return nil, fmt.Errorf("keep the text of a command: %w", keepErr)
	}
	out := make([]json.RawMessage, 0, len(entries))
	for _, a := range entries {
		b, err := json.Marshal(a)
		if err != nil {
			return nil, fmt.Errorf("encode attribution: %w", err)
		}
		out = append(out, b)
	}
	return out, nil
}

// previousPassStart returns when the latest earlier pass that saw the
// target whole started, by the engine's clock: a pass that wrote a
// generation or found nothing changed. Changes found now happened after
// it.
func (p *pass) previousPassStart(ctx context.Context) (time.Time, bool, error) {
	passes, err := p.e.store.Passes(ctx, p.target.Name, time.Time{})
	if err != nil {
		return time.Time{}, false, err
	}
	for i := len(passes) - 1; i >= 0; i-- {
		q := passes[i]
		if q.ID != p.rec.ID && (q.Generation != nil || q.Result == store.PassUnchanged) {
			return q.StartedAt, true, nil
		}
	}
	return time.Time{}, false, nil
}

// readEvidence runs the evidence script and parses what it sent. The
// period starts at since, moved to the host's clock by the difference
// between the two clocks measured now, and ends now. ok is false when
// nothing usable came back; the pass's errors then say why.
func (p *pass) readEvidence(ctx context.Context, since time.Time, users map[int64]string) (attribution.Events, attribution.Window, bool) {
	var ev attribution.Events
	fail := func(msg string) (attribution.Events, attribution.Window, bool) {
		p.addError(discovery.EvidenceKind, "", msg)
		return ev, attribution.Window{}, false
	}
	// The host's clock is not known before the script runs: the first
	// guess of the period's start in its terms is the engine's, with a
	// margin, and the script reads a little more than needed.
	script, err := discovery.EvidenceScript(p.rec.ID, p.e.kinds.Helpers(), p.target.Connector.Timeouts.Command, since.Add(-evidenceMargin).Add(p.skew))
	if err != nil {
		return fail(err.Error())
	}
	var out bytes.Buffer
	res, err := p.sess.Run(ctx, connector.Request{
		Script: script, Sudo: p.sudo(), Stdout: &out,
		Timeout: p.target.Connector.Timeouts.WithDefaults().Pass,
	})
	engineNow := p.e.now()
	if err != nil {
		return fail("the host's logs were not read: " + err.Error())
	}
	got, err := discovery.ReadEvidence(ctx, &out, p.rec.ID, evidenceLimit)
	if err == nil && (!got.Whole || res.ExitStatus != 0) {
		err = errors.New("the evidence script did not finish")
	}
	if err != nil {
		return fail("the host's logs were not read: " + err.Error())
	}
	for _, e := range got.Errors {
		kind := e.Kind
		if kind == discovery.ContentKind {
			kind = discovery.EvidenceKind
		}
		p.addError(kind, e.Scope, e.Message)
	}
	clock, err := attribution.ParseClock(got.Files["clock"])
	if err != nil {
		return fail(err.Error())
	}
	// The host's clock, less the engine's: the host's second is whole, so
	// a second of margin keeps the period's start from moving past a
	// record of the previous pass's first second.
	skew := clock.Now.Sub(engineNow.Truncate(time.Second))
	window := attribution.Window{From: since.Add(skew).Add(-time.Second), To: clock.Now.Add(time.Second)}
	files := got.Files
	for _, s := range []string{"apt-history.1", "apt-history"} {
		ev.Packages = append(ev.Packages, attribution.ParseAptHistory(files[s], clock.Zone)...)
	}
	for _, s := range []string{"dpkg.1", "dpkg"} {
		ev.Packages = append(ev.Packages, attribution.ParseDpkgLog(files[s], clock.Zone)...)
	}
	if p.dnf != nil {
		// dnf's history says who ran each transaction and how; its rpm
		// log, read when the history is not, says only what changed.
		ev.Packages = append(ev.Packages, attribution.DnfEvents(p.dnf.Transactions(window.From, window.To), users)...)
	} else {
		for _, s := range []string{"dnf-rpm.1", "dnf-rpm"} {
			ev.Packages = append(ev.Packages, attribution.ParseDnfRPMLog(files[s])...)
		}
	}
	ev.Commands, ev.Logins = attribution.ParseJournal(files["journal"])
	ev.Commands = append(ev.Commands, attribution.ParseSudoExport(files["journal-sudo"], users)...)
	ev.Audit = attribution.ParseAudit(files["audit"])
	for _, b := range files {
		clear(b)
	}
	return ev, window, true
}

// recordStatus returns the status of a stored object record.
func (e *Engine) recordStatus(ctx context.Context, h canonical.Digest) (map[string]any, error) {
	doc, err := e.store.Object(ctx, h)
	if err != nil {
		return nil, err
	}
	var rec struct {
		Status map[string]any `json:"status"`
	}
	if err := json.Unmarshal(doc, &rec); err != nil {
		return nil, fmt.Errorf("object %s: %w: %w", h, store.ErrCorrupt, err)
	}
	return rec.Status, nil
}

// generationAttributions decodes the attributions a generation records.
func generationAttributions(g store.Generation) ([]v1alpha1.Attribution, error) {
	out := make([]v1alpha1.Attribution, 0, len(g.Attribution))
	for _, raw := range g.Attribution {
		var a v1alpha1.Attribution
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("generation %d of %s: attribution: %w: %w", g.Seq, g.Target, store.ErrCorrupt, err)
		}
		out = append(out, a)
	}
	return out, nil
}

// attributionCounts counts a generation's attributions by confidence, or
// returns nil when it has none.
func attributionCounts(g store.Generation) (*v1alpha1.AttributionCounts, error) {
	list, err := generationAttributions(g)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	c := &v1alpha1.AttributionCounts{}
	for _, a := range list {
		switch a.Confidence {
		case v1alpha1.ConfidencePackage:
			c.Package++
		case v1alpha1.ConfidenceEvidence:
			c.Evidence++
		case v1alpha1.ConfidenceRun:
			c.Run++
			if a.Run != nil && len(a.Run.Notes) > 0 {
				c.Named++
			}
		default:
			c.Unknown++
		}
	}
	return c, nil
}

// attributionNote says in a few words how a generation's changes are
// attributed, to follow its summary: "; who changed it: 1 by a package
// manager, 2 by a user, 1 unknown". It is "" without attributions.
func attributionNote(c *v1alpha1.AttributionCounts) string {
	if c == nil {
		return ""
	}
	if c.Run > 0 && c.Package+c.Evidence+c.Unknown == 0 {
		return fmt.Sprintf("; changed by the run: %d, %d named by it", c.Run, c.Named)
	}
	return "; who changed it: " + causeCounts(c)
}

// causeCounts says how many changes each kind of cause made, leaving out
// the kinds with none: "1 by a package manager, 2 by a user, 1 unknown".
func causeCounts(c *v1alpha1.AttributionCounts) string {
	var parts []string
	if c.Package > 0 {
		parts = append(parts, fmt.Sprintf("%d by a package manager", c.Package))
	}
	if c.Evidence > 0 {
		parts = append(parts, fmt.Sprintf("%d by a user", c.Evidence))
	}
	if c.Unknown > 0 {
		parts = append(parts, fmt.Sprintf("%d unknown", c.Unknown))
	}
	return strings.Join(parts, ", ")
}

// diffAttributions returns what the generations after from, up to to,
// recorded about the objects a diff lists, in the order of the
// generations; none when to is not after from.
func (e *Engine) diffAttributions(ctx context.Context, name string, from, to int64, d v1alpha1.ObjectDiff) ([]v1alpha1.Attribution, error) {
	listed := map[string]bool{}
	for _, ids := range [][]string{d.Added, d.Removed, d.Changed} {
		for _, id := range ids {
			listed[id] = true
		}
	}
	var out []v1alpha1.Attribution
	for seq := from + 1; seq <= to && len(listed) > 0; seq++ {
		g, err := e.store.Generation(ctx, name, seq)
		if err != nil {
			return nil, err
		}
		list, err := generationAttributions(g)
		if err != nil {
			return nil, err
		}
		for _, a := range list {
			if listed[a.ID] {
				shown, err := e.showAttribution(ctx, a)
				if err != nil {
					return nil, err
				}
				out = append(out, shown)
			}
		}
	}
	return out, nil
}

// commandMayBeShown reports whether a command line may be kept and shown:
// the rule of a command line, since it can carry a password.
func commandMayBeShown(text string) bool {
	return files.SecretCommand(text) == ""
}

// showAttribution returns a stored attribution as it is shown. The keyed
// hash of a command line is never printed. A sudo command whose text was
// kept, and still may be shown, is given as CommandLine; any other is
// named in the record's Sensitive list, so that a change is still seen
// to have a command behind it. The decoded record is the caller's own to
// change.
func (e *Engine) showAttribution(ctx context.Context, a v1alpha1.Attribution) (v1alpha1.Attribution, error) {
	for i := range a.Evidence {
		ev := &a.Evidence[i]
		if ev.Command == "" {
			continue
		}
		hash := ev.Command
		ev.Command = ""
		if ev.Source == "sudo" {
			text, err := e.store.Kept(ctx, hash)
			switch {
			case err == nil:
				if commandMayBeShown(string(text)) {
					ev.CommandLine = string(text)
				}
				clear(text)
			case !errors.Is(err, store.ErrNotFound):
				return a, err
			}
		}
		if ev.CommandLine == "" {
			ev.Sensitive = append(ev.Sensitive, "command")
		}
	}
	return a, nil
}

// users maps the user IDs of the target's User objects to their names.
func (e *Engine) users(ctx context.Context, objects map[string]canonical.Digest) (map[int64]string, error) {
	out := map[int64]string{}
	for key, h := range objects {
		name, ok := strings.CutPrefix(key, "User/")
		if !ok {
			continue
		}
		st, err := e.recordStatus(ctx, h)
		if err != nil {
			return nil, err
		}
		if uid, ok := st["uid"].(float64); ok {
			out[int64(uid)] = name
		}
	}
	return out, nil
}

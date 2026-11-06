// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
)

// keepNotRead keeps the objects of a source the pass could not read. A
// kind that was read can still report a privilege gap for one file or
// directory (an error that says "permission denied", with the path as
// its scope): the objects the latest generation holds from that path, or
// from below it, and that this pass did not see, are added to objects
// with their record unchanged, instead of disappearing as if removed.
// What the kind read from is the field its declaration names (readFrom).
// A kind that read nothing at all is skipped or failed as a whole, which
// coverage handles; it is left alone here.
//
// It returns the sources concerned, each with the first pass that could
// not read it: the one of the latest generation when that generation
// already could not, else this pass.
func (p *pass) keepNotRead(ctx context.Context, doc *discovery.Document, latest *store.Generation, objects map[string]canonical.Digest) ([]store.NotRead, error) {
	if latest == nil || doc.Coverage == nil {
		return nil, nil
	}
	gaps := map[string][]string{}
	for _, e := range doc.Errors {
		if !discovery.PermissionDenied(e.Message) || !strings.HasPrefix(e.Scope, "/") ||
			!slices.Contains(doc.Coverage.KindsRead, e.Kind) {
			continue
		}
		if k, ok := p.e.kinds.Get(e.Kind); ok && k.ReadFrom != "" {
			gaps[e.Kind] = append(gaps[e.Kind], e.Scope)
		}
	}
	if len(gaps) == 0 {
		return nil, nil
	}
	type source struct{ kind, path string }
	kept := map[source][]string{}
	for _, key := range slices.Sorted(maps.Keys(latest.Objects)) {
		if _, seen := objects[key]; seen {
			continue
		}
		kind, id, _ := strings.Cut(key, "/")
		scopes := gaps[kind]
		if len(scopes) == 0 {
			continue
		}
		k, _ := p.e.kinds.Get(kind)
		src, ok, err := p.objectSource(ctx, k, key, id, latest.Objects[key])
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		// The most precise gap names the source: a file inside a
		// directory that was also reported.
		best := ""
		for _, s := range scopes {
			if kinds.Covers(s, src) && len(s) > len(best) {
				best = s
			}
		}
		if best == "" {
			continue
		}
		objects[key] = latest.Objects[key]
		kept[source{kind, best}] = append(kept[source{kind, best}], key)
	}
	since := map[source]string{}
	if o := latest.Observation; o != nil {
		for _, n := range o.NotRead {
			since[source{n.Kind, n.Source}] = n.PassID
		}
	}
	out := make([]store.NotRead, 0, len(kept))
	for s, keys := range kept {
		out = append(out, store.NotRead{Kind: s.kind, Source: s.path, PassID: cmp.Or(since[s], doc.PassID), Objects: keys})
	}
	slices.SortFunc(out, func(a, b store.NotRead) int {
		return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Source, b.Source))
	})
	return out, nil
}

// keptContentFields are the fields of a File record that describe its
// content, which a pass that could not read the file keeps from the
// record before: the keyed hash of the content, the stored content, and
// what the engine decided about it. Mode, owner, size and the package's
// facts come from listing the file, which the pass could do.
var keptContentFields = []string{
	files.SHA256MacField, files.ContentHashField, files.ContentField,
	files.BinaryField, files.OversizeField, files.ContentExcludedField,
}

// keepContent handles a file the pass could list and not read (a crontab
// of mode 600 on a target run without root): its record would lose the
// hashes and the stored content, and its diff would show them removed.
// The fields of the earlier record that describe the content are put back
// into objs, so that only what the pass really saw differs, and the file
// is returned as a source not read, with Kept set to store.KeptContent.
// A file the earlier generation holds no content for is left alone: there
// is nothing to keep.
func (p *pass) keepContent(ctx context.Context, doc *discovery.Document, objs []discovery.Object, latest *store.Generation) ([]store.NotRead, error) {
	if latest == nil {
		return nil, nil
	}
	denied := map[string]bool{}
	for _, e := range doc.Errors {
		if e.Kind == discovery.ContentKind && strings.HasPrefix(e.Scope, "/") && discovery.PermissionDenied(e.Message) {
			denied[e.Scope] = true
		}
	}
	if len(denied) == 0 {
		return nil, nil
	}
	since := map[string]string{}
	if o := latest.Observation; o != nil {
		for _, n := range o.NotRead {
			if n.Kind == discovery.ContentKind && n.Kept == store.KeptContent {
				since[n.Source] = n.PassID
			}
		}
	}
	var out []store.NotRead
	for i := range objs {
		o := &objs[i]
		if o.Kind != discovery.ContentKind || !denied[o.ID] || o.Status[files.TypeField] != "file" {
			continue
		}
		if _, read := o.Status[files.SHA256MacField]; read {
			continue
		}
		key := objectKey(o.Kind, o.ID)
		h, ok := latest.Objects[key]
		if !ok {
			continue
		}
		rec, err := p.e.readRecord(ctx, key, h)
		if err != nil {
			return nil, err
		}
		prev, _ := rec["status"].(map[string]any)
		kept := false
		for _, f := range keptContentFields {
			if v, ok := prev[f]; ok {
				o.Status[f] = v
				kept = true
			}
		}
		if kept {
			out = append(out, store.NotRead{
				Kind: o.Kind, Source: o.ID, PassID: cmp.Or(since[o.ID], doc.PassID),
				Kept: store.KeptContent, Objects: []string{key},
			})
		}
	}
	return out, nil
}

// mergeNotRead joins two lists of sources not read, sorted by kind and
// path.
func mergeNotRead(a, b []store.NotRead) []store.NotRead {
	out := append(slices.Clone(a), b...)
	slices.SortFunc(out, func(x, y store.NotRead) int {
		return cmp.Or(strings.Compare(x.Kind, y.Kind), strings.Compare(x.Source, y.Source), strings.Compare(x.Kept, y.Kept))
	})
	return out
}

// objectSource returns the path an object of kind k was read from, from
// its identity or from its stored record.
func (p *pass) objectSource(ctx context.Context, k *kinds.Kind, key, id string, h canonical.Digest) (string, bool, error) {
	if len(k.Identity) == 1 && k.Identity[0] == k.ReadFrom {
		src, ok := k.Source(id, nil)
		return src, ok, nil
	}
	rec, err := p.e.readRecord(ctx, key, h)
	if err != nil {
		return "", false, err
	}
	status, _ := rec["status"].(map[string]any)
	src, ok := k.Source(id, status)
	return src, ok, nil
}

// sameNotRead reports whether two lists of sources not read name the same
// sources, objects and passes.
func sameNotRead(a, b []store.NotRead) bool {
	return slices.EqualFunc(a, b, func(x, y store.NotRead) bool {
		return x.Kind == y.Kind && x.Source == y.Source && x.PassID == y.PassID && x.Kept == y.Kept && slices.Equal(x.Objects, y.Objects)
	})
}

// latestNotRead is what the latest generation could not read.
func latestNotRead(g *store.Generation) []store.NotRead {
	if g == nil || g.Observation == nil {
		return nil
	}
	return g.Observation.NotRead
}

// apiNotRead turns the sources not read into their API form; nil for
// none.
func apiNotRead(list []store.NotRead) []v1alpha1.SourceNotRead {
	if len(list) == 0 {
		return nil
	}
	out := make([]v1alpha1.SourceNotRead, len(list))
	for i, n := range list {
		out[i] = v1alpha1.SourceNotRead{Kind: n.Kind, Source: n.Source, PassID: n.PassID, Kept: n.Kept, Objects: slices.Clone(n.Objects)}
	}
	return out
}

// notReadNote says in a few words which sources a generation could not
// read when the previous one could, or "" for none: "not read: Cron
// /etc/crontab (2 objects kept)", "File /etc/crontab (content kept)".
func notReadNote(prev, cur []store.NotRead) string {
	had := map[string]bool{}
	for _, n := range prev {
		had[n.Kind+" "+n.Source+" "+n.Kept] = true
	}
	var parts []string
	for _, n := range cur {
		if had[n.Kind+" "+n.Source+" "+n.Kept] {
			continue
		}
		if n.Kept == store.KeptContent {
			parts = append(parts, n.Kind+" "+n.Source+" (content kept)")
			continue
		}
		if n.Kept == store.KeptPackageCheck {
			parts = append(parts, n.Kind+" "+n.Source+" (package check kept)")
			continue
		}
		parts = append(parts, n.Kind+" "+n.Source+" ("+plural(len(n.Objects), "object")+" kept)")
	}
	if len(parts) == 0 {
		return ""
	}
	return "not read: " + strings.Join(parts, ", ")
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// ownershipField says who owns a file: "package", "none" or "unknown".
const ownershipField = "ownership"

// packageCheckStopped reports whether the File kind's check against the
// package manager (dpkg --verify, rpm -V, or the fast check) did not
// finish in this pass: it then said nothing about which package files
// differ from their package.
func packageCheckStopped(doc *discovery.Document) bool {
	for _, e := range doc.Errors {
		if e.Kind == discovery.ContentKind && e.Scope == "verify" {
			return true
		}
	}
	return false
}

// keepPackageModified handles a pass whose package check did not finish.
// Such a pass cannot tell whether a package file differs from its
// package: without the check, the records of package files would lose
// packageModified (a change on every one of them), and a changed file
// outside the places the File kind walks, which only the check finds,
// would vanish as if removed. The earlier record's packageModified is
// put back into the record of each package file this pass listed; the
// changed or missing package files this pass did not list are kept whole
// by keepUnchecked. Each file kept this way is returned as a source not
// read, with Kept set to store.KeptPackageCheck.
func (p *pass) keepPackageModified(ctx context.Context, doc *discovery.Document, objs []discovery.Object, latest *store.Generation) ([]store.NotRead, error) {
	if latest == nil || !packageCheckStopped(doc) {
		return nil, nil
	}
	since := packageCheckSince(latest)
	var out []store.NotRead
	for i := range objs {
		o := &objs[i]
		if o.Kind != discovery.ContentKind || o.Status[ownershipField] != "package" {
			continue
		}
		if _, checked := o.Status[packageModifiedField]; checked {
			continue
		}
		key := objectKey(o.Kind, o.ID)
		h, ok := latest.Objects[key]
		if !ok {
			continue
		}
		rec, err := p.e.readRecord(ctx, key, h)
		if err != nil {
			return nil, err
		}
		prev, _ := rec["status"].(map[string]any)
		v, ok := prev[packageModifiedField]
		if !ok {
			continue
		}
		o.Status[packageModifiedField] = v
		out = append(out, store.NotRead{
			Kind: o.Kind, Source: o.ID, PassID: cmp.Or(since[o.ID], doc.PassID),
			Kept: store.KeptPackageCheck, Objects: []string{key},
		})
	}
	return out, nil
}

// keepUnchecked is the second half of keepPackageModified: once the
// pass's objects are known, the File objects of the latest generation
// that this pass did not list, and that were package files found changed
// or missing, are added to objects unchanged.
func (p *pass) keepUnchecked(ctx context.Context, doc *discovery.Document, latest *store.Generation, objects map[string]canonical.Digest) ([]store.NotRead, error) {
	if latest == nil || doc.Coverage == nil || !packageCheckStopped(doc) ||
		!slices.Contains(doc.Coverage.KindsRead, discovery.ContentKind) {
		return nil, nil
	}
	since := packageCheckSince(latest)
	var out []store.NotRead
	for _, key := range slices.Sorted(maps.Keys(latest.Objects)) {
		kind, id, _ := strings.Cut(key, "/")
		if kind != discovery.ContentKind {
			continue
		}
		if _, seen := objects[key]; seen {
			continue
		}
		rec, err := p.e.readRecord(ctx, key, latest.Objects[key])
		if err != nil {
			return nil, err
		}
		prev, _ := rec["status"].(map[string]any)
		if prev[ownershipField] != "package" {
			continue
		}
		if modified, _ := prev[packageModifiedField].(bool); !modified && prev[files.TypeField] != "missing" {
			continue
		}
		objects[key] = latest.Objects[key]
		out = append(out, store.NotRead{
			Kind: kind, Source: id, PassID: cmp.Or(since[id], doc.PassID),
			Kept: store.KeptPackageCheck, Objects: []string{key},
		})
	}
	return out, nil
}

// packageCheckSince maps each file kept for want of a package check in
// the latest generation to the first pass that could not check it.
func packageCheckSince(latest *store.Generation) map[string]string {
	since := map[string]string{}
	if o := latest.Observation; o != nil {
		for _, n := range o.NotRead {
			if n.Kind == discovery.ContentKind && n.Kept == store.KeptPackageCheck {
				since[n.Source] = n.PassID
			}
		}
	}
	return since
}

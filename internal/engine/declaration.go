// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
)

// elsewhere are the kinds a declaration leaves out, with the rule that
// counts them: the host does not declare them.
var elsewhere = map[string]string{
	"ContainerMount": "declared by the container engine, not on the host",
}

// declaredSummary is the summary of a state with the kinds that are
// declared elsewhere counted, not listed.
func declaredSummary(s *v1alpha1.StateSummary) *v1alpha1.StateSummary {
	if s == nil {
		return nil
	}
	out := *s
	out.Kinds = slices.Clone(s.Kinds)
	for i, k := range out.Kinds {
		if rule := elsewhere[k.Kind]; rule != "" {
			out.Kinds[i].Counted += k.Listed
			out.Kinds[i].Listed = 0
			out.Kinds[i].Rule = rule
		}
	}
	return &out
}

// headWidth is the width the lines at the head of a declaration are
// wrapped to.
const headWidth = 78

// Declaration returns the declaration of a server as one generation
// recorded it: the resources that define it (those a state lists), each
// with the fields of its kind that a declaration sets and that differ
// from the kind's defaults. Values that are sensitive are left out, with a
// note. File content is part of the declaration, or of Declaration.Files,
// under the rules of a diff's content.
func (e *Engine) Declaration(ctx context.Context, req v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error) {
	if req.InlineLimit < 0 {
		return nil, invalidf("the content limit cannot be negative")
	}
	limit := cmp.Or(req.InlineLimit, v1alpha1.DefaultInlineLimit)
	list, err := e.Objects(ctx, v1alpha1.ObjectsRequest{Name: req.Name, Generation: req.Generation, Readable: true, ByKindOrder: true})
	if err != nil {
		return nil, err
	}
	g, err := e.store.Generation(ctx, req.Name, list.Generation)
	if err != nil {
		return nil, err
	}
	ls, err := e.newLister(ctx, req.Name, g)
	if err != nil {
		return nil, err
	}
	excludes, err := e.contentExcludes(ctx, req.Name)
	if err != nil {
		return nil, err
	}
	groups, err := e.groupNames(ctx, g)
	if err != nil {
		return nil, err
	}
	causes, err := e.changeCauses(ctx, req.Name, g, ls.states)
	if err != nil {
		return nil, err
	}

	d := &v1alpha1.Declaration{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindSpec},
		Metadata: v1alpha1.DeclarationMeta{Name: req.Name, Annotations: map[string]string{
			"lemano.dev/generated-from": e.generatedFrom(ctx, req.Name, g),
		}},
		Spec: v1alpha1.DeclarationSpec{
			Targets:   v1alpha1.DeclarationTargets{Names: []string{req.Name}},
			Resources: []v1alpha1.DeclaredGroup{},
		},
	}
	if req.Files {
		d.Files = map[string][]byte{}
	}
	dc := &declareContext{groupNames: groups, ctx: ctx, e: e, gen: g}
	byKind := map[string][]v1alpha1.DeclaredResource{}
	var kindOrder []string
	var counts countedObjects
	for _, item := range list.Items {
		key := objectKey(item.Kind, item.ID)
		k, ok := e.kinds.Get(item.Kind)
		if !ok || elsewhere[item.Kind] != "" {
			continue
		}
		status, err := e.objectStatus(ctx, key, g.Objects[key])
		if err != nil {
			return nil, err
		}
		// An object that differs from the baseline is never counted away:
		// it is declared with the comment that says when it changed.
		_, changed := causes[key]
		if item.Kind == "FirewallRule" && !changed && ownedByContainerEngine(status) {
			counts.add(item.Kind, engineRule)
			continue
		}
		dc.kind = k
		dc.declareCounted = changed
		res, err := e.declareResource(k, item.ID, status, dc)
		if err != nil {
			return nil, err
		}
		if dc.err != nil {
			return nil, dc.err
		}
		if why := undeclarableReason(item.Kind, status); why != "" && len(res.Spec) == 0 && !changed {
			counts.add(item.Kind, why)
			continue
		}
		if c, ok := causes[key]; ok {
			res.Comments = append([]string{c}, res.Comments...)
		}
		if item.Kind == "File" {
			if err := e.declareContent(ctx, req, d, &res, item.ID, status, excludes, limit); err != nil {
				return nil, err
			}
			res.Order = specOrder(k, res.Spec)
		}
		if _, seen := byKind[item.Kind]; !seen {
			kindOrder = append(kindOrder, item.Kind)
		}
		byKind[item.Kind] = append(byKind[item.Kind], res)
	}
	for _, kind := range kindOrder {
		k, _ := e.kinds.Get(kind)
		d.Spec.Resources = append(d.Spec.Resources, groupResources(k, byKind[kind]))
	}
	d.Head = declarationHead(req.Name, declaredSummary(list.Summary), counts)
	return d, nil
}

// declareResource builds one resource of a declaration from an object's
// status and checks it against the kind's schema.
func (e *Engine) declareResource(k *kinds.Kind, id string, status map[string]any, c *declareContext) (v1alpha1.DeclaredResource, error) {
	res := v1alpha1.DeclaredResource{Kind: k.Name, Name: id, Spec: map[string]any{}}
	fn, ok := declarers[k.Name]
	if !ok {
		return res, nil
	}
	spec, notes := fn(c, id, status)
	for _, f := range k.SpecFields() {
		v, set := spec[f.Name]
		if !set || f.HasDefault && sameValue(v, f.Default) {
			continue
		}
		res.Spec[f.Name] = v
	}
	res.Order = specOrder(k, res.Spec)
	if err := k.ValidateSpec(res.Spec); err != nil {
		return res, fmt.Errorf("declaration of %s %s: %w", k.Name, id, err)
	}
	res.Comments = append(res.Comments, notes...)
	return res, nil
}

// specOrder lists the fields of a spec in the order the kind's schema
// gives them.
func specOrder(k *kinds.Kind, spec map[string]any) []string {
	var order []string
	for _, f := range k.SpecFields() {
		if _, ok := spec[f.Name]; ok {
			order = append(order, f.Name)
		}
	}
	return order
}

// sameValue compares a declared value with a default decoded from the
// schema, where numbers are float64.
func sameValue(a, b any) bool {
	if n, ok := intOf(a); ok {
		m, ok := intOf(b)
		return ok && n == m
	}
	return fmt.Sprint(a) == fmt.Sprint(b) && fmt.Sprintf("%T", a) == fmt.Sprintf("%T", b)
}

// declareContent gives a file's content to its resource: inside the
// declaration, or in Files with a source that names it; or the reason it
// is not written. Only a file whose declaration holds its content.
func (e *Engine) declareContent(ctx context.Context, req v1alpha1.DeclarationRequest, d *v1alpha1.Declaration, res *v1alpha1.DeclaredResource, id string, status map[string]any, excludes []string, limit int64) error {
	if status[files.TypeField] != "file" {
		return nil
	}
	fc, err := e.fileContent(ctx, v1alpha1.ContentSafe, id, status, excludes)
	if err != nil {
		return fmt.Errorf("content of %s: %w", id, err)
	}
	defer clear(fc.Data)
	reason := fc.Reason
	if reason == "" && int64(len(fc.Data)) > limit {
		reason = v1alpha1.ContentNotShownTooLarge
	}
	if reason != "" {
		res.Comments = append(res.Comments, "content not written: "+v1alpha1.ContentNotShownText(reason, fc.SecretRule))
		return nil
	}
	if !req.Files {
		res.Spec["content"] = string(fc.Data)
		return nil
	}
	rel, ok := sourcePath(id)
	if !ok {
		res.Comments = append(res.Comments, "content not written: the path cannot name a file beside the declaration")
		return nil
	}
	d.Files[rel] = slices.Clone(fc.Data)
	res.Spec["source"] = rel
	return nil
}

// sourcePath is where a file's content goes beside the declaration: its
// path under files/. A path that is not absolute and clean has none.
func sourcePath(id string) (string, bool) {
	if !path.IsAbs(id) || path.Clean(id) != id || id == "/" {
		return "", false
	}
	return "files" + id, true
}

// groupNames maps the numbers of the generation's groups to their names.
func (e *Engine) groupNames(ctx context.Context, g store.Generation) (map[int64]string, error) {
	out := map[int64]string{}
	for key, h := range g.Objects {
		name, ok := strings.CutPrefix(key, "Group/")
		if !ok {
			continue
		}
		st, err := e.objectStatus(ctx, key, h)
		if err != nil {
			return nil, err
		}
		if gid, ok := intOf(st["gid"]); ok {
			if _, dup := out[gid]; !dup {
				out[gid] = name
			}
		}
	}
	return out, nil
}

// generatedFrom says which generation a declaration comes from and which
// baseline it was compared with.
func (e *Engine) generatedFrom(ctx context.Context, name string, g store.Generation) string {
	s := fmt.Sprintf("%s, generation %d (%s)", name, g.Seq, g.CreatedAt.UTC().Format(time.RFC3339))
	if ref, _, err := e.baseline(ctx, name); err == nil {
		s += ", baseline generation " + strconv.FormatInt(ref.Seq, 10)
	}
	return s
}

// changeCauses says, for each object that differs from the baseline, in
// which generation it changed and by whom, in the words of the comment
// above its resource. Without a baseline there is none.
func (e *Engine) changeCauses(ctx context.Context, name string, g store.Generation, states map[string]string) (map[string]string, error) {
	out := map[string]string{}
	if len(states) == 0 {
		return out, nil
	}
	ref, _, err := e.baseline(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for key, st := range states {
		if st == v1alpha1.ObjectChanged || st == v1alpha1.ObjectAdded {
			want[key] = true
		}
	}
	if len(want) == 0 || g.Seq <= ref.Seq {
		for key := range want {
			out[key] = changeText(states[key], nil, nil)
		}
		return out, nil
	}
	// The generation after which an object last differed from the one
	// before it is the one that changed it.
	prev, err := e.store.Generation(ctx, name, ref.Seq)
	if err != nil {
		return nil, err
	}
	at := map[string]*store.Generation{}
	for seq := ref.Seq + 1; seq <= g.Seq; seq++ {
		cur, err := e.store.Generation(ctx, name, seq)
		if err != nil {
			return nil, err
		}
		for key := range want {
			if h, ok := cur.Objects[key]; ok && h != prev.Objects[key] {
				at[key] = &cur
			}
		}
		prev = cur
	}
	attributions := map[int64]map[string]v1alpha1.GroupAttribution{}
	for key := range want {
		gen := at[key]
		if gen == nil {
			out[key] = changeText(states[key], nil, nil)
			continue
		}
		byID, ok := attributions[gen.Seq]
		if !ok {
			byID = map[string]v1alpha1.GroupAttribution{}
			if err := recordCauses(byID, *gen); err != nil {
				return nil, err
			}
			attributions[gen.Seq] = byID
		}
		var ga *v1alpha1.GroupAttribution
		if a, ok := byID[key]; ok {
			ga = &a
		}
		out[key] = changeText(states[key], &gen.Seq, ga)
	}
	return out, nil
}

// changeText is the comment line above a resource that differs from the
// baseline.
func changeText(state string, seq *int64, by *v1alpha1.GroupAttribution) string {
	verb := "changed"
	if state == v1alpha1.ObjectAdded {
		verb = "added"
	}
	s := verb
	if seq != nil {
		s += " in generation " + strconv.FormatInt(*seq, 10)
	} else {
		s += " since the baseline"
	}
	if by == nil || by.Confidence == v1alpha1.ConfidenceUnknown {
		return s + ", not attributed"
	}
	return s + " by " + causeText(*by)
}

// causeText says who or what made a change, from what is recorded.
func causeText(a v1alpha1.GroupAttribution) string {
	switch a.Confidence {
	case v1alpha1.ConfidenceRun:
		s := a.Source + " run " + a.Run
		if a.Note != "" {
			s += ": " + a.Note
		}
		return s
	case v1alpha1.ConfidenceLemano:
		return "lemano " + a.Source
	case v1alpha1.ConfidencePackage:
		s := "a package operation"
		var how []string
		if a.Source != "" {
			how = append(how, strings.TrimSpace(a.Source+" "+a.Action))
		}
		if a.User != "" {
			how = append(how, a.User)
		}
		if len(how) > 0 {
			s += " (" + strings.Join(how, ", ") + ")"
		}
		return s
	}
	by := a.User
	if by == "" {
		by = "hand, user unknown"
	}
	if a.Source != "" {
		by += " (" + a.Source + ")"
	}
	return by
}

// declarationHead says, as lines of comment, what the declaration lists
// and what it only counts.
func declarationHead(name string, s *v1alpha1.StateSummary, extra countedObjects) []string {
	if s == nil {
		return nil
	}
	var listed, counted int
	for _, k := range s.Kinds {
		listed += k.Listed
		counted += k.Counted
	}
	// What the declaration leaves out of the objects listed is counted as
	// well.
	listed -= extra.total()
	counted += extra.total()
	lines := wrapHead(fmt.Sprintf("Declaration of the %d of the %d objects read on %s that define the server.", listed, listed+counted, name), "", "")
	if counted > 0 {
		lines = append(lines, "The others are counted, not listed:")
		for _, k := range s.Kinds {
			if k.Counted > 0 {
				lines = append(lines, wrapHead(fmt.Sprintf("%s %d: %s", k.Kind, k.Counted, k.Rule), "  ", "    ")...)
			}
			for _, c := range extra.of(k.Kind) {
				lines = append(lines, wrapHead(fmt.Sprintf("%s %d: %s", k.Kind, c.n, c.reason), "  ", "    ")...)
			}
		}
	}
	if s.MissingFromBaseline > 0 {
		lines = append(lines, wrapHead(fmt.Sprintf("%d objects of the baseline are missing from the generation and cannot be listed (lemano diff %s --baseline names them).", s.MissingFromBaseline, name), "", "  ")...)
	}
	return append(lines, "lemano state pull "+name+" --all gives every object, as it was recorded.")
}

// wrapHead wraps text to headWidth, the first line starting with first
// and the others with rest.
func wrapHead(text, first, rest string) []string {
	var out []string
	line := first
	empty := true
	for _, w := range strings.Fields(text) {
		if !empty && len(line)+1+len(w) > headWidth {
			out = append(out, line)
			line, empty = rest, true
		}
		if !empty {
			line += " "
		}
		line += w
		empty = false
	}
	return append(out, line)
}

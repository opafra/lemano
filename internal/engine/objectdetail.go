// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
)

// Object returns one object of a generation of a target, with its
// conditions and notes, the fields that are sensitive, how it compares
// with the target's baseline and, for a file, why its content is not
// given. The content is never part of the answer.
func (e *Engine) Object(ctx context.Context, req v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) {
	if err := e.requireTarget(ctx, req.Name); err != nil {
		return nil, err
	}
	var (
		g   store.Generation
		err error
	)
	if req.Generation == nil {
		g, err = e.store.LatestGeneration(ctx, req.Name)
	} else {
		g, err = e.store.Generation(ctx, req.Name, *req.Generation)
	}
	if err != nil {
		return nil, err
	}
	hash, ok := g.Objects[req.Address]
	if !ok {
		return nil, invalidf("generation %d of %s has no object %q: list the objects with: lemano state list %s", g.Seq, req.Name, req.Address, req.Name)
	}
	kind, id, _ := strings.Cut(req.Address, "/")
	k, known := e.kinds.Get(kind)
	status, err := e.objectStatus(ctx, req.Address, hash)
	if err != nil {
		return nil, err
	}
	seq := g.Seq
	item := v1alpha1.ObjectItem{Target: req.Name, Generation: &seq, Kind: kind, ID: id,
		Conditions: []v1alpha1.ObjectCondition{}, Status: status}
	if known && k.HasExpressions() {
		env, err := e.condEnv()
		if err != nil {
			return nil, err
		}
		apply(&item, k.Evaluate(ctx, env, status))
	}
	detail := &v1alpha1.ObjectDetail{Item: item}
	if !known {
		k = nil
	}
	detail.Sensitive = sensitiveFields(k, status)
	if detail.Baseline, err = e.objectBaseline(ctx, req.Name, req.Address, g, k); err != nil {
		return nil, err
	}
	if kind == "File" {
		if detail.Content, err = e.objectContent(ctx, req.Name, id, status); err != nil {
			return nil, err
		}
	}
	return detail, nil
}

// State returns the recorded state of one generation of a target: its
// facts and every object with its stored status, or with req.Readable
// the objects that define the server, under the rules of Objects.
func (e *Engine) State(ctx context.Context, req v1alpha1.StateRequest) (*v1alpha1.StateList, error) {
	list, err := e.Objects(ctx, v1alpha1.ObjectsRequest{Name: req.Name, Generation: req.Generation, IncludeStatus: true, Readable: req.Readable, ByKindOrder: true})
	if err != nil {
		return nil, err
	}
	g, err := e.store.Generation(ctx, req.Name, list.Generation)
	if err != nil {
		return nil, err
	}
	out := &v1alpha1.StateList{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindStateList},
		Target:   req.Name, Generation: list.Generation, Items: list.Items, Summary: list.Summary,
	}
	if out.Summary != nil {
		out.Summary.All = "lemano state pull " + req.Name + " --all"
	}
	if g.Observation != nil && len(g.Observation.Facts) > 0 {
		facts, err := generationFacts(g)
		if err != nil {
			return nil, err
		}
		out.Facts = apiFacts(facts)
		if req.Readable && out.Facts != nil && out.Facts.SSH != nil {
			// The full effective sshd settings are the longest part of
			// the facts; what defines the server is in the files.
			ssh := *out.Facts.SSH
			ssh.Effective = nil
			out.Facts.SSH = &ssh
		}
	}
	return out, nil
}

// objectBaseline compares one object of g with the target's baseline, or
// returns nil when the target has none. An object whose record differs
// only in the version of the kind that read it is in sync, as in a diff.
func (e *Engine) objectBaseline(ctx context.Context, name, key string, g store.Generation, k *kinds.Kind) (*v1alpha1.ObjectBaseline, error) {
	ref, base, err := e.baseline(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &v1alpha1.ObjectBaseline{Generation: ref.Seq, State: v1alpha1.ObjectInSync}
	bh, inBase := base.Objects[key]
	if !inBase {
		out.State = v1alpha1.ObjectAdded
		return out, nil
	}
	if bh == g.Objects[key] {
		return out, nil
	}
	ra, err := e.readRecord(ctx, key, bh)
	if err != nil {
		return nil, err
	}
	rb, err := e.readRecord(ctx, key, g.Objects[key])
	if err != nil {
		return nil, err
	}
	delete(ra, "kindVersion")
	delete(rb, "kindVersion")
	if fields := diffRecords(k, ra, rb); len(fields) > 0 {
		out.State = v1alpha1.ObjectChanged
		out.Fields = fields
	}
	return out, nil
}

// objectContent says whether the content of a file is withheld by the
// rules of a diff's content, and why. An object that is not a regular
// file has none.
func (e *Engine) objectContent(ctx context.Context, name, path string, status map[string]any) (*v1alpha1.ObjectContent, error) {
	excludes, err := e.contentExcludes(ctx, name)
	if err != nil {
		return nil, err
	}
	fc, err := e.fileContent(ctx, v1alpha1.ContentSafe, path, status, excludes)
	if err != nil {
		return nil, err
	}
	clear(fc.Data)
	if fc.Reason == v1alpha1.ContentNotAFile {
		return nil, nil
	}
	return &v1alpha1.ObjectContent{Reason: fc.Reason, SecretRule: fc.SecretRule}, nil
}

// sensitiveFields lists, as JSON Pointers into the record, the leaves of
// a status that hold a sensitive value: those the kind declares, or, for a
// kind the engine no longer knows, a keyed hash.
func sensitiveFields(k *kinds.Kind, status map[string]any) []string {
	var out []string
	var walk func(path []string, v any)
	walk = func(path []string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for name, c := range x {
				walk(append(slices.Clip(path), name), c)
			}
			return
		case []any:
			for i, c := range x {
				walk(append(slices.Clip(path), strconv.Itoa(i)), c)
			}
			return
		}
		if k != nil && k.IsSensitive(path) || k == nil && valueHoldsKeyedHash(v) {
			out = append(out, pointer(append([]string{"status"}, path...)))
		}
	}
	walk(nil, status)
	slices.SortFunc(out, comparePaths)
	return out
}

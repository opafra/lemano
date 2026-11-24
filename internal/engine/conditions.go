// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/cond"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
)

// condEnv returns the environment conditions are evaluated in. It is built
// at the first use, because only the commands that show conditions need
// it, and it carries the store's key: sealed("text") in an expression is
// the stored form of a sensitive value.
func (e *Engine) condEnv() (*cond.Env, error) {
	e.condOnce.Do(func() { e.condEnvValue, e.condEnvErr = cond.New(e.seal) })
	return e.condEnvValue, e.condEnvErr
}

// Objects returns the objects of one generation of a target, with the
// conditions and notes their kinds declare. Conditions are computed from
// the stored status now, not read from the generation: they are never
// stored.
func (e *Engine) Objects(ctx context.Context, req v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
	if err := e.requireTarget(ctx, req.Name); err != nil {
		return nil, err
	}
	if req.Kind != "" {
		if _, ok := e.kinds.Get(req.Kind); !ok {
			return nil, invalidf("unknown kind %q: want one of %s", req.Kind, strings.Join(e.kinds.Names(), ", "))
		}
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
	env, err := e.condEnv()
	if err != nil {
		return nil, err
	}
	out := &v1alpha1.ObjectList{Target: req.Name, Generation: g.Seq, Items: []v1alpha1.ObjectItem{}}
	// With Readable, an object is listed or counted by the rules of a
	// state; narrowing to the flagged objects leaves nothing to count,
	// for they are always listed.
	summarise := req.Readable && !req.Flagged
	var (
		ls     *lister
		counts = map[string]*summaryCount{}
	)
	if req.Readable {
		if ls, err = e.newLister(ctx, req.Name, g); err != nil {
			return nil, err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(g.Objects)) {
		kind, id, _ := strings.Cut(key, "/")
		if req.Kind != "" && kind != req.Kind {
			continue
		}
		k, known := e.kinds.Get(kind)
		judge := known && k.HasExpressions()
		if !judge && !req.IncludeStatus && req.Flagged {
			continue
		}
		item := v1alpha1.ObjectItem{Kind: kind, ID: id, Conditions: []v1alpha1.ObjectCondition{}}
		var status map[string]any
		if judge || req.IncludeStatus || req.Readable {
			status, err = e.objectStatus(ctx, key, g.Objects[key])
			if err != nil {
				return nil, err
			}
			if judge {
				apply(&item, k.Evaluate(ctx, env, status))
			}
		}
		if req.Readable {
			listed, err := ls.listed(ctx, item, status)
			if err != nil {
				return nil, err
			}
			if summarise {
				c := counts[kind]
				if c == nil {
					c = &summaryCount{}
					counts[kind] = c
				}
				if listed {
					c.listed++
				} else {
					c.counted++
				}
			}
			if !listed {
				continue
			}
			if req.IncludeStatus {
				status = readable(k, kind, status)
			}
		}
		if req.IncludeStatus {
			item.Status = status
		}
		if req.Flagged && len(item.Conditions) == 0 && len(item.Notes) == 0 && len(item.Problems) == 0 {
			continue
		}
		out.Items = append(out.Items, item)
	}
	if summarise {
		out.Summary = buildSummary(counts, ls.missing(req.Kind), "")
	}
	if req.ByKindOrder {
		inKindOrder(out.Items, out.Summary)
	}
	return out, nil
}

// apply copies an evaluation into an item.
func apply(item *v1alpha1.ObjectItem, ev kinds.Evaluation) {
	for _, c := range ev.Conditions {
		item.Conditions = append(item.Conditions, v1alpha1.ObjectCondition{
			Type: c.Name, Status: c.Status, Reason: c.Reason, Message: c.Message,
		})
	}
	item.Notes = ev.Notes
	item.Problems = ev.Problems
}

// objectConditionCounts counts, for the latest generation of a target,
// the objects that have each condition their kind declares.
func (e *Engine) objectConditionCounts(ctx context.Context, g store.Generation) ([]v1alpha1.ObjectConditionCount, error) {
	env, err := e.condEnv()
	if err != nil {
		return nil, err
	}
	type slot struct{ kind, typ, status string }
	counts := map[slot]int{}
	for _, key := range slices.Sorted(maps.Keys(g.Objects)) {
		kind, _, _ := strings.Cut(key, "/")
		k, ok := e.kinds.Get(kind)
		if !ok || len(k.Conditions) == 0 {
			continue
		}
		status, err := e.objectStatus(ctx, key, g.Objects[key])
		if err != nil {
			return nil, err
		}
		for _, c := range k.Evaluate(ctx, env, status).Conditions {
			counts[slot{kind, c.Name, c.Status}]++
		}
	}
	var out []v1alpha1.ObjectConditionCount
	for s, n := range counts {
		out = append(out, v1alpha1.ObjectConditionCount{Kind: s.kind, Type: s.typ, Status: s.status, Count: n})
	}
	slices.SortFunc(out, func(a, b v1alpha1.ObjectConditionCount) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Type, b.Type), cmp.Compare(a.Status, b.Status))
	})
	return out, nil
}

// objectStatus reads the stored record behind an object of a generation
// and returns its status, with numbers as int64 or float64 so expressions
// compare them as numbers.
func (e *Engine) objectStatus(ctx context.Context, key string, h canonical.Digest) (map[string]any, error) {
	raw, err := e.store.Object(ctx, h)
	if err != nil {
		return nil, fmt.Errorf("object %s: %w", key, err)
	}
	var rec struct {
		Kind   string         `json:"kind"`
		ID     string         `json:"id"`
		Status map[string]any `json:"status"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&rec); err != nil {
		return nil, fmt.Errorf("object %s: %w: %w", key, store.ErrCorrupt, err)
	}
	if objectKey(rec.Kind, rec.ID) != key {
		return nil, fmt.Errorf("object %s: %w: the record names %s", key, store.ErrCorrupt, objectKey(rec.Kind, rec.ID))
	}
	if rec.Status == nil {
		rec.Status = map[string]any{}
	}
	for name, v := range rec.Status {
		rec.Status[name] = numbers(v)
	}
	return rec.Status, nil
}

// numbers converts the json.Number values of a decoded document to int64,
// or float64 when they are not whole.
func numbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := strconv.ParseInt(string(x), 10, 64); err == nil {
			return i
		}
		f, _ := x.Float64()
		return f
	case map[string]any:
		for k, c := range x {
			x[k] = numbers(c)
		}
	case []any:
		for i, c := range x {
			x[i] = numbers(c)
		}
	}
	return v
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/store"
)

// splitKindUpdates takes out of d.Changed the objects whose two records
// differ in the version of the kind that read them and in nothing else,
// and counts them per kind and version pair in d.KindUpdated. A new
// version of a kind writes every record of the kind again, so that one
// upgrade would otherwise show as a change of each object on the server
// when nothing changed there. An object whose content changed as well
// stays in d.Changed. a and b are the two generations' object maps.
func (e *Engine) splitKindUpdates(ctx context.Context, d *v1alpha1.ObjectDiff, a, b map[string]canonical.Digest) error {
	if len(d.Changed) == 0 {
		return nil
	}
	type update struct{ kind, from, to string }
	counts := map[update]int{}
	kept := d.Changed[:0]
	for _, key := range d.Changed {
		ra, err := e.readRecord(ctx, key, a[key])
		if err != nil {
			return err
		}
		rb, err := e.readRecord(ctx, key, b[key])
		if err != nil {
			return err
		}
		from, _ := ra["kindVersion"].(string)
		to, _ := rb["kindVersion"].(string)
		delete(ra, "kindVersion")
		delete(rb, "kindVersion")
		if from == to || !reflect.DeepEqual(ra, rb) {
			kept = append(kept, key)
			continue
		}
		kind, _, _ := strings.Cut(key, "/")
		counts[update{kind, from, to}]++
	}
	d.Changed = kept
	d.KindUpdated = nil
	for u, n := range counts {
		d.KindUpdated = append(d.KindUpdated, v1alpha1.KindUpdate{Kind: u.kind, From: u.from, To: u.to, Objects: n})
	}
	slices.SortFunc(d.KindUpdated, func(x, y v1alpha1.KindUpdate) int {
		return cmp.Or(strings.Compare(x.Kind, y.Kind), strings.Compare(x.From, y.From), strings.Compare(x.To, y.To))
	})
	return nil
}

// diffGenerations compares the objects of two stored generations: what
// diffObjectsByKind says, with the objects that only a new version of
// their kind rewrote counted apart (splitKindUpdates).
//
// What the target's first full package check found, when it falls between
// the two and the objects are still as it found them, is listed apart
// (firstCheckBetween).
func (e *Engine) diffGenerations(ctx context.Context, a, b store.Generation) (v1alpha1.ObjectDiff, []v1alpha1.KindChange, error) {
	d, kinds, err := e.diffObjectMaps(ctx, a.Objects, b.Objects, generationKindStates(a), generationKindStates(b))
	if err != nil {
		return d, kinds, err
	}
	first, err := e.firstCheckBetween(ctx, a, b)
	if err != nil {
		return d, kinds, err
	}
	if first != nil {
		applyFirstCheck(&d, first, b.Objects)
	}
	return d, kinds, nil
}

// diffObjectMaps is diffObjectsByKind with the kind updates taken out of
// the changed objects. sa and sb are the kindStates of the two sides.
func (e *Engine) diffObjectMaps(ctx context.Context, a, b map[string]canonical.Digest, sa, sb map[string]string) (v1alpha1.ObjectDiff, []v1alpha1.KindChange, error) {
	d, kinds := diffObjectsByKind(a, b, sa, sb)
	if err := e.splitKindUpdates(ctx, &d, a, b); err != nil {
		return d, nil, err
	}
	return d, kinds, nil
}

// kindUpdatesNote says in a few words which kinds were read with another
// version, or "" for none: "Package kind updated 1.0.0 -> 1.1.0 (181
// objects)".
func kindUpdatesNote(updates []v1alpha1.KindUpdate) string {
	parts := make([]string, len(updates))
	for i, u := range updates {
		parts[i] = u.Kind + " kind updated " + u.From + " -> " + u.To + " (" + plural(u.Objects, "object") + ")"
	}
	return strings.Join(parts, ", ")
}

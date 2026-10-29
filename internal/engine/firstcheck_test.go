// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/store"
)

// TestApplyFirstCheck: what the first full package check found is listed
// apart while the object keeps the record the check wrote; once it
// changes again, it is a change like any other.
func TestApplyFirstCheck(t *testing.T) {
	found, later := canonical.Sum([]byte("found")), canonical.Sum([]byte("later"))
	first := &store.FirstPackageCheck{
		Differ:  []store.PackageFinding{{Object: "File//usr/sbin/foo", Record: found}},
		Missing: []store.PackageFinding{{Object: "File//var/lib/apt/lists/partial", Record: found}},
	}
	d := v1alpha1.ObjectDiff{
		Added:   []string{"File//etc/new", "File//usr/sbin/foo", "File//var/lib/apt/lists/partial"},
		Changed: []string{"File//etc/hosts"},
		Fields:  map[string][]v1alpha1.FieldChange{"File//etc/hosts": nil},
	}
	applyFirstCheck(&d, first, map[string]canonical.Digest{
		"File//usr/sbin/foo": found, "File//var/lib/apt/lists/partial": found,
	})
	if !slices.Equal(d.Added, []string{"File//etc/new"}) || !slices.Equal(d.Changed, []string{"File//etc/hosts"}) ||
		d.FirstPackageCheck == nil || !slices.Equal(d.FirstPackageCheck.Differ, []string{"/usr/sbin/foo"}) || !slices.Equal(d.FirstPackageCheck.Missing, []string{"/var/lib/apt/lists/partial"}) {
		t.Errorf("as found: %+v", d)
	}

	// A later edit of a file the check found: a normal change.
	d = v1alpha1.ObjectDiff{Changed: []string{"File//usr/sbin/foo"}}
	applyFirstCheck(&d, first, map[string]canonical.Digest{"File//usr/sbin/foo": later})
	if !slices.Equal(d.Changed, []string{"File//usr/sbin/foo"}) || d.FirstPackageCheck != nil {
		t.Errorf("edited after the check: %+v", d)
	}
}

// TestOnlyFirstCheck: a summary period whose only generation is the one
// the first full package check wrote, with nothing else changed, leaves
// the target unchanged.
func TestOnlyFirstCheck(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := h.store.PutTarget(ctx, store.Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	seq := int64(3)
	if err := h.store.PutPackageFiles(ctx, store.PackageFiles{Target: "web", Table: []byte("x"), FullCheckAt: time.Now(), FirstCheckSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	found := &v1alpha1.FirstPackageCheck{Missing: []string{"/var/lib/apt/lists/partial"}}
	for _, c := range []struct {
		name string
		ts   v1alpha1.TargetSummary
		want bool
	}{
		{"only the first check", v1alpha1.TargetSummary{FirstPackageCheck: found, Generations: []v1alpha1.SummaryGeneration{{Seq: 3}}}, true},
		{"another generation too", v1alpha1.TargetSummary{FirstPackageCheck: found, Generations: []v1alpha1.SummaryGeneration{{Seq: 2}, {Seq: 3}}}, false},
		{"an object changed too", v1alpha1.TargetSummary{FirstPackageCheck: found, ObjectsChanged: 1, Generations: []v1alpha1.SummaryGeneration{{Seq: 3}}}, false},
		{"no first check", v1alpha1.TargetSummary{Generations: []v1alpha1.SummaryGeneration{{Seq: 3}}}, false},
	} {
		got, err := h.eng.onlyFirstCheck(ctx, "web", c.ts)
		if err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s: only the first check = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestFirstCheckBetween: the findings apply to a comparison only when the
// generation the first check wrote is after its older side and up to its
// newer one, so drift against an older baseline does not count them.
func TestFirstCheckBetween(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := h.store.PutTarget(ctx, store.Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	seq := int64(3)
	if err := h.store.PutPackageFiles(ctx, store.PackageFiles{Target: "web", Table: []byte("x"), FullCheckAt: time.Now(), FirstCheckSeq: &seq}); err != nil {
		t.Fatal(err)
	}
	first := &store.FirstPackageCheck{Differ: []store.PackageFinding{{Object: "File//usr/sbin/foo"}}}
	gen := func(s int64, f *store.FirstPackageCheck) store.Generation {
		return store.Generation{Target: "web", Seq: s, Observation: &store.Observation{FirstPackageCheck: f}}
	}
	for _, c := range []struct {
		a, b int64
		want bool
	}{{2, 3, true}, {3, 4, false}, {0, 2, false}} {
		var b store.Generation
		if c.b == 3 {
			b = gen(3, first)
		} else {
			b = gen(c.b, nil)
		}
		got, err := h.eng.firstCheckBetween(ctx, gen(c.a, nil), b)
		if err != nil {
			t.Fatal(err)
		}
		if (got != nil) != c.want {
			t.Errorf("%d..%d: findings %v, want %v", c.a, c.b, got, c.want)
		}
	}
	// Once set, the generation stays, whatever later tables say.
	if err := h.store.PutPackageFiles(ctx, store.PackageFiles{Target: "web", Table: []byte("y"), FullCheckAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	pf, err := h.store.PackageFiles(ctx, "web")
	if err != nil || pf.FirstCheckSeq == nil || *pf.FirstCheckSeq != 3 {
		t.Errorf("first check generation after a later put: %v, %v", pf.FirstCheckSeq, err)
	}
}

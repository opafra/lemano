// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

func seqPtr(n int64) *int64 { return &n }

// TestBaseline is acceptance item 2 of L1.2 on the engine: a generation
// is accepted as the baseline, diff --baseline and get target show each
// object in sync, changed, added or missing, and setting the same
// baseline again changes nothing.
func TestBaseline(t *testing.T) {
	h := newHarness(t)
	h.host("web-07",
		inventory(sysctl("a", "1"), sysctl("b", "1"), sysctl("c", "1")),
		inventory(sysctl("a", "1"), sysctl("b", "2"), sysctl("d", "1")),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)

	// Nothing to show yet.
	shown, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07", Show: true})
	if err != nil || shown.Baseline != nil || shown.Set {
		t.Fatalf("show without a baseline = %+v, %v; want none", shown, err)
	}
	if _, err := h.eng.DiffBaseline(t.Context(), "web-07", -1, DiffOptions{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("diff --baseline without one: err = %v, want ErrNotFound", err)
	}

	set, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"})
	if err != nil {
		t.Fatalf("Baseline: %v", err)
	}
	g0, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !set.Set || set.Baseline == nil || set.Baseline.Seq != 0 || set.Baseline.Hash != g0.Hash.String() ||
		set.Baseline.SetBy != "tester" || set.Baseline.InSync != 3 || set.Baseline.Changed+set.Baseline.Added+set.Baseline.Missing != 0 {
		t.Errorf("Baseline = %+v, want generation 0 set by tester, 3 objects in sync", set.Baseline)
	}
	again, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07", Seq: seqPtr(0)})
	if err != nil || again.Set || again.Baseline.SetAt != set.Baseline.SetAt {
		t.Errorf("setting the same baseline again = %+v, %v; want it unchanged", again, err)
	}

	if r := h.discoverFull(t, tg); r.Generation == nil || *r.Generation != 1 {
		t.Fatalf("second pass = %+v, want generation 1", r)
	}
	d, err := h.eng.DiffBaseline(t.Context(), "web-07", -1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wantStates := map[string]string{
		"Sysctl/a": v1alpha1.ObjectInSync, "Sysctl/b": v1alpha1.ObjectChanged,
		"Sysctl/c": v1alpha1.ObjectMissing, "Sysctl/d": v1alpha1.ObjectAdded,
	}
	if diff := cmp.Diff(wantStates, d.States); diff != "" {
		t.Errorf("diff --baseline states (-want +got):\n%s", diff)
	}
	if d.From != 0 || d.To != 1 || d.Baseline == nil || d.Baseline.Seq != 0 {
		t.Errorf("diff --baseline compares %d -> %d with baseline %+v, want 0 -> 1", d.From, d.To, d.Baseline)
	}
	wantFields := []v1alpha1.FieldChange{{Path: "/status/live", Op: "replace", From: json.RawMessage(`"1"`), To: json.RawMessage(`"2"`)}}
	if diff := cmp.Diff(wantFields, d.Objects.Fields["Sysctl/b"]); diff != "" {
		t.Errorf("diff --baseline fields of Sysctl/b (-want +got):\n%s", diff)
	}
	// Against generation 0 itself, everything is in sync.
	same, err := h.eng.DiffBaseline(t.Context(), "web-07", 0, DiffOptions{})
	if err != nil || len(same.States) != 3 || same.States["Sysctl/c"] != v1alpha1.ObjectInSync {
		t.Errorf("diff --baseline 0 = %+v, %v; want three objects in sync", same, err)
	}

	got, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	b := got.Status.Baseline
	if b == nil || b.Seq != 0 || b.Generation != 1 || b.InSync != 1 || b.Changed != 1 || b.Added != 1 || b.Missing != 1 {
		t.Errorf("get target baseline = %+v, want generation 0 against 1: 1 in sync, 1 changed, 1 added, 1 missing", b)
	}

	// A new baseline moves the reference: everything is in sync again.
	moved, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"})
	if err != nil || !moved.Set || moved.Baseline.Seq != 1 || moved.Baseline.InSync != 3 {
		t.Errorf("Baseline to the latest = %+v, %v; want generation 1, 3 in sync", moved, err)
	}
}

func TestBaselineRefused(t *testing.T) {
	h := newHarness(t)
	h.host("web-07", inventory(sysctl("a", "1")))
	h.discoverFull(t, target("web-07", nil))
	for _, tc := range []struct {
		name string
		req  v1alpha1.BaselineRequest
		want error
	}{
		{"unknown target", v1alpha1.BaselineRequest{Name: "db-01"}, ErrNotFound},
		{"no such generation", v1alpha1.BaselineRequest{Name: "web-07", Seq: seqPtr(4)}, ErrNotFound},
		{"negative generation", v1alpha1.BaselineRequest{Name: "web-07", Seq: seqPtr(-1)}, ErrInvalid},
		{"show and set", v1alpha1.BaselineRequest{Name: "web-07", Seq: seqPtr(0), Show: true}, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := h.eng.Baseline(t.Context(), tc.req); !errors.Is(err, tc.want) {
				t.Errorf("Baseline(%+v): err = %v, want %v", tc.req, err, tc.want)
			}
		})
	}
	// The lock is taken to set a baseline.
	lk, err := h.locker.Acquire(t.Context(), "web-07", "discover")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lk.Release(t.Context()) }()
	var held *LockHeldError
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"}); !errors.As(err, &held) {
		t.Errorf("Baseline while the target is locked: err = %v, want a held lock", err)
	}
}

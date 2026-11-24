// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

func seqPtr(n int64) *int64 { return &n }

// TestBaseline checks that a generation is accepted as the baseline,
// diff --baseline and target show show each object in sync, changed,
// added or missing, and setting the same baseline again changes
// nothing.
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
		t.Errorf("target show baseline = %+v, want generation 0 against 1: 1 in sync, 1 changed, 1 added, 1 missing", b)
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

// acceptedHarness makes generation 0 (a=1, b=1, c=1), then generation 1
// in which a changed to 2, b is gone, and d is new: three kinds of
// change to choose from, with generation 0 as the baseline.
func acceptedHarness(t *testing.T) (*harness, func(v1alpha1.BaselineRequest) *v1alpha1.BaselineResponse) {
	t.Helper()
	h := newHarness(t)
	h.host("web-07",
		inventory(sysctl("a", "1"), sysctl("b", "1"), sysctl("c", "1")),
		inventory(sysctl("a", "2"), sysctl("c", "1"), sysctl("d", "1")),
		evidenceResponse(time.Now(), ""),
		inventory(sysctl("a", "3"), sysctl("c", "1"), sysctl("d", "1")),
		evidenceResponse(time.Now(), ""),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"}); err != nil {
		t.Fatal(err)
	}
	h.discoverFull(t, tg)
	return h, func(req v1alpha1.BaselineRequest) *v1alpha1.BaselineResponse {
		t.Helper()
		req.Name = "web-07"
		resp, err := h.eng.Baseline(t.Context(), req)
		if err != nil {
			t.Fatalf("Baseline(%+v): %v", req, err)
		}
		return resp
	}
}

func baselineStates(t *testing.T, h *harness) map[string]string {
	t.Helper()
	d, err := h.eng.DiffBaseline(t.Context(), "web-07", -1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return d.States
}

// TestBaselineAcceptOneOfTwoChanges: the baseline takes the chosen
// objects of a later generation, each as it is there; the rest keep
// their state in the baseline's own generation.
func TestBaselineAcceptOneOfTwoChanges(t *testing.T) {
	h, baseline := acceptedHarness(t)
	want := map[string]string{
		"Sysctl/a": v1alpha1.ObjectChanged, "Sysctl/b": v1alpha1.ObjectMissing,
		"Sysctl/c": v1alpha1.ObjectInSync, "Sysctl/d": v1alpha1.ObjectAdded,
	}
	if diff := cmp.Diff(want, baselineStates(t, h)); diff != "" {
		t.Fatalf("states before (-want +got):\n%s", diff)
	}

	resp := baseline(v1alpha1.BaselineRequest{Only: []string{"Sysctl/a"}})
	if !resp.Set || !slices.Equal(resp.AcceptedNow, []string{"Sysctl/a"}) || resp.Baseline.Seq != 0 {
		t.Errorf("response = %+v, want Sysctl/a accepted and the baseline still generation 0", resp)
	}
	wantAccepted := []v1alpha1.AcceptedObject{{ID: "Sysctl/a", Generation: 1}}
	if diff := cmp.Diff(wantAccepted, resp.Baseline.Accepted); diff != "" {
		t.Errorf("accepted objects (-want +got):\n%s", diff)
	}
	want["Sysctl/a"] = v1alpha1.ObjectInSync
	if diff := cmp.Diff(want, baselineStates(t, h)); diff != "" {
		t.Errorf("states after (-want +got):\n%s", diff)
	}
	if b := resp.Baseline; b.InSync != 2 || b.Changed != 0 || b.Added != 1 || b.Missing != 1 {
		t.Errorf("counts = %+v, want 2 in sync, 1 added, 1 missing", b)
	}
	// What target show shows, and where the diff says it comes from.
	got, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil || len(got.Status.Baseline.Accepted) != 1 || got.Status.Baseline.Changed != 0 {
		t.Errorf("target show baseline = %+v, %v", got.Status.Baseline, err)
	}
	d, err := h.eng.DiffBaseline(t.Context(), "web-07", -1, DiffOptions{})
	if err != nil || d.From != 0 || len(d.Baseline.Accepted) != 1 || d.Baseline.Accepted[0].Generation != 1 {
		t.Errorf("diff --baseline = %+v, %v", d.Baseline, err)
	}
	// History is as it was: two generations, none written for this.
	if hist, err := h.eng.History(t.Context(), "web-07", false); err != nil || len(hist.Generations) != 2 {
		t.Errorf("history = %v, %v; want two generations", hist, err)
	}
	// Once accepted, the object no longer differs: naming it again is
	// refused, and nothing changes.
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07", Only: []string{"Sysctl/a"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("accepting it again: err = %v, want ErrInvalid", err)
	}
}

// TestBaselineAcceptARemoval: an object that generation 1 no longer has
// is accepted as absent, and by its identity alone.
func TestBaselineAcceptARemoval(t *testing.T) {
	h, baseline := acceptedHarness(t)
	resp := baseline(v1alpha1.BaselineRequest{Only: []string{"b"}})
	if !slices.Equal(resp.AcceptedNow, []string{"Sysctl/b"}) {
		t.Fatalf("accepted now = %v, want Sysctl/b", resp.AcceptedNow)
	}
	if diff := cmp.Diff([]v1alpha1.AcceptedObject{{ID: "Sysctl/b", Generation: 1, Absent: true}}, resp.Baseline.Accepted); diff != "" {
		t.Errorf("accepted objects (-want +got):\n%s", diff)
	}
	states := baselineStates(t, h)
	if _, there := states["Sysctl/b"]; there {
		t.Errorf("an object accepted as absent still has a state: %v", states)
	}
	if states["Sysctl/a"] != v1alpha1.ObjectChanged || states["Sysctl/d"] != v1alpha1.ObjectAdded {
		t.Errorf("the others were affected: %v", states)
	}
}

// TestBaselineSkip: --skip takes every object that differs except the
// ones it names.
func TestBaselineSkip(t *testing.T) {
	h, baseline := acceptedHarness(t)
	resp := baseline(v1alpha1.BaselineRequest{Skip: []string{"Sysctl/a"}})
	if !slices.Equal(resp.AcceptedNow, []string{"Sysctl/b", "Sysctl/d"}) {
		t.Fatalf("accepted now = %v, want Sysctl/b and Sysctl/d", resp.AcceptedNow)
	}
	states := baselineStates(t, h)
	if states["Sysctl/a"] != v1alpha1.ObjectChanged || states["Sysctl/d"] != v1alpha1.ObjectInSync || len(states) != 3 {
		t.Errorf("states = %v, want a changed, c and d in sync, b gone", states)
	}
}

// TestBaselineAcceptedObjectChangesAgain: an accepted object is compared
// with what was accepted, not with the baseline's generation.
func TestBaselineAcceptedObjectChangesAgain(t *testing.T) {
	h, baseline := acceptedHarness(t)
	baseline(v1alpha1.BaselineRequest{Only: []string{"Sysctl/a"}})
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.DiffBaseline(t.Context(), "web-07", -1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if d.States["Sysctl/a"] != v1alpha1.ObjectChanged || !slices.Equal(d.Objects.Changed, []string{"Sysctl/a"}) {
		t.Fatalf("states = %v, changed = %v; want Sysctl/a changed again", d.States, d.Objects.Changed)
	}
	// The change shown is from the accepted value (2) to the new one (3).
	fields := d.Objects.Fields["Sysctl/a"]
	if len(fields) != 1 || string(fields[0].From) != `"2"` || string(fields[0].To) != `"3"` {
		t.Errorf("fields = %+v, want 2 -> 3", fields)
	}
}

// TestBaselineMoveClearsAcceptances: moving the baseline as a whole, even
// to the generation it already is, ends what was accepted into it.
func TestBaselineMoveClearsAcceptances(t *testing.T) {
	h, baseline := acceptedHarness(t)
	baseline(v1alpha1.BaselineRequest{Only: []string{"Sysctl/a", "Sysctl/d"}})
	moved := baseline(v1alpha1.BaselineRequest{Seq: seqPtr(0)})
	if !moved.Set || len(moved.Baseline.Accepted) != 0 || moved.Baseline.Seq != 0 {
		t.Fatalf("moving to the same generation = %+v, want the acceptances ended", moved)
	}
	if st := baselineStates(t, h); st["Sysctl/a"] != v1alpha1.ObjectChanged {
		t.Errorf("states = %v, want Sysctl/a changed again", st)
	}
	// With none left, the same move changes nothing.
	if again := baseline(v1alpha1.BaselineRequest{Seq: seqPtr(0)}); again.Set {
		t.Errorf("moving to the same generation again = %+v", again)
	}
	baseline(v1alpha1.BaselineRequest{Only: []string{"Sysctl/a"}})
	if m := baseline(v1alpha1.BaselineRequest{Seq: seqPtr(1)}); !m.Set || len(m.Baseline.Accepted) != 0 || m.Baseline.Seq != 1 {
		t.Errorf("moving to generation 1 = %+v", m)
	}
}

func TestBaselineAcceptRefused(t *testing.T) {
	h, _ := acceptedHarness(t)
	for _, tc := range []struct {
		name string
		req  v1alpha1.BaselineRequest
		want error
	}{
		{"a name that does not differ", v1alpha1.BaselineRequest{Only: []string{"Sysctl/c"}}, ErrInvalid},
		{"a mistyped name", v1alpha1.BaselineRequest{Skip: []string{"Sysctl/zz"}}, ErrInvalid},
		{"only and skip", v1alpha1.BaselineRequest{Only: []string{"Sysctl/a"}, Skip: []string{"Sysctl/b"}}, ErrInvalid},
		{"show", v1alpha1.BaselineRequest{Only: []string{"Sysctl/a"}, Show: true}, ErrInvalid},
		{"no such generation", v1alpha1.BaselineRequest{Only: []string{"Sysctl/a"}, Seq: seqPtr(9)}, ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.req.Name = "web-07"
			if _, err := h.eng.Baseline(t.Context(), tc.req); !errors.Is(err, tc.want) {
				t.Errorf("Baseline(%+v): err = %v, want %v", tc.req, err, tc.want)
			}
		})
	}
	if st := baselineStates(t, h); st["Sysctl/a"] != v1alpha1.ObjectChanged {
		t.Errorf("a refused request changed the baseline: %v", st)
	}
	// Without a baseline there is nothing to take objects into.
	h2 := newHarness(t)
	h2.host("web-07", inventory(sysctl("a", "1")))
	h2.discoverFull(t, target("web-07", nil))
	if _, err := h2.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07", Only: []string{"Sysctl/a"}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("accepting without a baseline: err = %v, want ErrNotFound", err)
	}
}

// TestSummarySinceAcceptedBaseline: the changes since the baseline do not
// count what was accepted into it.
func TestSummarySinceAcceptedBaseline(t *testing.T) {
	h, baseline := acceptedHarness(t)
	baseline(v1alpha1.BaselineRequest{Only: []string{"Sysctl/a", "Sysctl/b"}})
	sum, err := h.eng.Summary(t.Context(), SummaryInput{Since: v1alpha1.SinceBaseline})
	if err != nil || len(sum.Targets) != 1 {
		t.Fatalf("Summary = %+v, %v", sum, err)
	}
	if got := sum.Targets[0].ObjectsChanged; got != 1 {
		t.Errorf("objects changed since the baseline = %d, want 1 (only Sysctl/d is left)", got)
	}
}

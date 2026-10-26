// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/kinds"
	builtin "github.com/opafra/lemano/kinds"
)

// sysctlKindsAt is the Sysctl kind declared with another version.
func sysctlKindsAt(t *testing.T, version string) *kinds.Set {
	t.Helper()
	m := fstest.MapFS{}
	for _, name := range []string{"helpers.sh", "sysctl/kind.yaml", "sysctl/schema.json", "sysctl/read.sh"} {
		b, err := fs.ReadFile(builtin.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		if name == "sysctl/kind.yaml" {
			b = bytes.Replace(b, []byte("version: 1.0.0"), []byte("version: "+version), 1)
		}
		m[name] = &fstest.MapFile{Data: b}
	}
	set, err := kinds.Load(m)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// TestKindUpdateIsNotAnObjectChange: a new version of a kind writes each of
// its records again. The generation is written, since its records differ,
// and diff, history and discover name the kind update once; no object is
// listed as changed, none is attributed, and against a baseline each is in
// sync. An object whose content changed as well is a change like any other.
func TestKindUpdateIsNotAnObjectChange(t *testing.T) {
	h := newHarness(t)
	h.host("web-07",
		inventory(sysctl("vm.swappiness", "60"), sysctl("net.ipv4.ip_forward", "0")),
		inventory(sysctl("vm.swappiness", "60"), sysctl("net.ipv4.ip_forward", "0")),
		inventory(sysctl("vm.swappiness", "60"), sysctl("net.ipv4.ip_forward", "0")),
		inventory(sysctl("vm.swappiness", "10"), sysctl("net.ipv4.ip_forward", "0")),
		evidenceResponse(time.Now(), ""),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"}); err != nil {
		t.Fatal(err)
	}

	h.eng.kinds = sysctlKindsAt(t, "1.1.0")
	second := h.discoverFull(t, tg)
	if second.Result != v1alpha1.PassChanged || second.Generation == nil || *second.Generation != 1 {
		t.Fatalf("second pass = %+v, want generation 1: the records differ", second)
	}
	want := v1alpha1.ObjectDiff{
		Added: []string{}, Removed: []string{}, Changed: []string{},
		KindUpdated: []v1alpha1.KindUpdate{{Kind: "Sysctl", From: "1.0.0", To: "1.1.0", Objects: 2}},
	}
	if second.Objects == nil || !cmp.Equal(*second.Objects, want) {
		t.Errorf("second pass objects = %+v, want %+v", second.Objects, want)
	}
	if n := len(h.fake.Calls()); n != 2 {
		t.Errorf("%d scripts ran in two passes, want no log read for a kind update", n)
	}
	g1, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(g1.Attribution) != 0 {
		t.Errorf("generation 1 attributes %s, want nothing: no object changed", g1.Attribution)
	}

	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !cmp.Equal(d.Objects, want) || len(d.Attribution) != 0 {
		t.Errorf("diff 0 1 = objects %+v, attribution %+v; want %+v", d.Objects, d.Attribution, want)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if s := hist.Generations[1].Summary; s != "no fact changed; Sysctl kind updated 1.0.0 -> 1.1.0 (2 objects)" {
		t.Errorf("history summary = %q", s)
	}
	db, err := h.eng.DiffBaseline(t.Context(), "web-07", -1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for key, state := range db.States {
		if state != v1alpha1.ObjectInSync {
			t.Errorf("%s is %s against the baseline, want in sync", key, state)
		}
	}
	if len(db.States) != 2 {
		t.Errorf("states = %v, want the two objects", db.States)
	}
	if got, err := h.eng.GetTarget(t.Context(), "web-07"); err != nil || got.Status.Baseline == nil || got.Status.Baseline.InSync != 2 || got.Status.Baseline.Changed != 0 {
		t.Errorf("baseline status = %+v, %v; want 2 in sync", got.Status.Baseline, err)
	}

	// The same version again: nothing to write.
	if third := h.discoverFull(t, tg); third.Result != v1alpha1.PassUnchanged || third.Generation != nil {
		t.Errorf("third pass = %+v, want unchanged", third)
	}

	// A new version and a change of content together: that object is a
	// change, the other one a kind update.
	h.eng.kinds = sysctlKindsAt(t, "1.2.0")
	fourth := h.discoverFull(t, tg)
	if fourth.Generation == nil || *fourth.Generation != 2 {
		t.Fatalf("fourth pass = %+v, want generation 2", fourth)
	}
	want = v1alpha1.ObjectDiff{
		Added: []string{}, Removed: []string{}, Changed: []string{"Sysctl/vm.swappiness"},
		KindUpdated: []v1alpha1.KindUpdate{{Kind: "Sysctl", From: "1.1.0", To: "1.2.0", Objects: 1}},
	}
	if fourth.Objects == nil || !cmp.Equal(*fourth.Objects, want) {
		t.Errorf("fourth pass objects = %+v, want %+v", fourth.Objects, want)
	}
	g2, err := h.store.Generation(t.Context(), "web-07", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(g2.Attribution) != 1 {
		t.Errorf("generation 2 attributes %d objects, want only the changed one", len(g2.Attribution))
	}
	if s := v1alpha1.KindUpdateText(want.KindUpdated[0]); s != "Sysctl: kind updated 1.1.0 -> 1.2.0, 1 object, no content change" {
		t.Errorf("KindUpdateText = %q", s)
	}
}

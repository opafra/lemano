// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

func runPass(t *testing.T, h *harness, tg targets.Target, run *v1alpha1.OutsideRun) v1alpha1.DiscoverResult {
	t.Helper()
	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: []targets.Target{tg}, Run: run})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	return resp.Results[0]
}

// TestOutsideRun: the pass after a run of another tool writes a
// generation of trigger run that describes the run, and the changes since
// the run's pass before are attributed to the run, with the notes of the
// hints that name each object. The pass before the run is an ordinary
// discover.
func TestOutsideRun(t *testing.T) {
	h := newBuiltinHarness(t)
	clock := &fakeClock{t: time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)}
	h.eng.now = clock.now
	v1, v2 := []byte("level=1\n"), []byte("level=2\n")
	h.host("web-07",
		inventory(builtinFile("/etc/app.conf", v1), sysctl("vm.swappiness", "60")),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v1}),
		// The pass before the run: nothing changed.
		inventory(builtinFile("/etc/app.conf", v1), sysctl("vm.swappiness", "60")),
		// The pass after it.
		inventory(builtinFile("/etc/app.conf", v2), sysctl("vm.swappiness", "10")),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v2}),
		evidenceResponse(clock.t.Add(2*time.Minute), ""),
	)
	tg := target("web-07", nil)
	runPass(t, h, tg, nil)
	run := v1alpha1.OutsideRun{Tool: "ansible", ID: "r-1", Title: "site.yml", Unit: "task", Meta: map[string]string{"playbook": "site.yml"}}
	before := run
	before.Phase = v1alpha1.RunBefore
	clock.t = clock.t.Add(time.Minute)
	if r := runPass(t, h, tg, &before); r.Result != v1alpha1.PassUnchanged {
		t.Fatalf("pass before = %+v", r)
	}
	after := run
	after.Phase = v1alpha1.RunAfter
	after.Hints = []v1alpha1.RunHint{{Path: "/etc", Note: "Deploy etc"}, {Path: "/etc/app.conf", Note: "Deploy app"}, {Object: "Package/nginx", Note: "Install"}}
	clock.t = clock.t.Add(time.Minute)
	r := runPass(t, h, tg, &after)
	if r.Generation == nil || *r.Generation != 1 {
		t.Fatalf("pass after = %+v", r)
	}
	if c := r.Attribution; c == nil || c.Run != 2 || c.Named != 1 {
		t.Errorf("result attribution = %+v, want 2 by the run and 1 of them named", c)
	}
	g, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	if g.Trigger.Type != store.TriggerRun || g.Trigger.Outside == nil || g.Trigger.Outside.ID != "r-1" || g.Trigger.Outside.Meta["playbook"] != "site.yml" {
		t.Fatalf("trigger = %+v", g.Trigger)
	}
	got := attributions(t, h, 1)
	app, sys := got["File//etc/app.conf"], got["Sysctl/vm.swappiness"]
	if app.Confidence != v1alpha1.ConfidenceRun || app.Run == nil || !slices.Equal(app.Run.Notes, []string{"Deploy app", "Deploy etc"}) {
		t.Errorf("app.conf = %+v", app)
	}
	if sys.Confidence != v1alpha1.ConfidenceRun || sys.Run == nil || sys.Run.Title != "site.yml" || len(sys.Run.Notes) != 0 {
		t.Errorf("vm.swappiness = %+v, want the run without a note", sys)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	gs := hist.Generations[1]
	if gs.Trigger != v1alpha1.TriggerRun || gs.Run == nil || gs.Run.Title != "site.yml" ||
		gs.Summary != "ansible run site.yml by tester: 2 changed; all 2 by the run, 1 matched to the task that made them" {
		t.Errorf("history = %+v", gs)
	}
}

// TestOutsideRunWithoutItsPassBefore: when the latest pass before the
// pass after a run is not the run's pass before, the period holds more
// than the run: the generation still records the run, but its changes are
// attributed as any others.
func TestOutsideRunWithoutItsPassBefore(t *testing.T) {
	h := newBuiltinHarness(t)
	clock := &fakeClock{t: time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)}
	h.eng.now = clock.now
	v1, v2 := []byte("level=1\n"), []byte("level=2\n")
	h.host("web-07",
		inventory(builtinFile("/etc/app.conf", v1)),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v1}),
		inventory(builtinFile("/etc/app.conf", v1)),
		inventory(builtinFile("/etc/app.conf", v2)),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v2}),
		evidenceResponse(clock.t.Add(2*time.Minute), ""),
	)
	tg := target("web-07", nil)
	runPass(t, h, tg, nil)
	clock.t = clock.t.Add(time.Minute)
	runPass(t, h, tg, &v1alpha1.OutsideRun{Tool: "ansible", ID: "other", Phase: v1alpha1.RunBefore})
	clock.t = clock.t.Add(time.Minute)
	r := runPass(t, h, tg, &v1alpha1.OutsideRun{Tool: "ansible", ID: "r-2", Phase: v1alpha1.RunAfter,
		Hints: []v1alpha1.RunHint{{Path: "/etc/app.conf", Note: "Deploy"}}})
	if r.Generation == nil {
		t.Fatalf("pass after = %+v", r)
	}
	if c := r.Attribution; c == nil || c.Run != 0 {
		t.Errorf("result attribution = %+v, want nothing attributed to the run", c)
	}
	if a := attributions(t, h, 1)["File//etc/app.conf"]; a.Confidence == v1alpha1.ConfidenceRun || a.Run != nil {
		t.Errorf("app.conf = %+v, want it attributed as any change", a)
	}
}

// TestOutsideRunWhosePassBeforeFailed: the run's own pass before did not
// see the target whole, so the period since the last good pass holds more
// than the run: no change is attributed to it.
func TestOutsideRunWhosePassBeforeFailed(t *testing.T) {
	h := newBuiltinHarness(t)
	clock := &fakeClock{t: time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)}
	h.eng.now = clock.now
	v1, v2 := []byte("level=1\n"), []byte("level=2\n")
	h.host("web-07",
		inventory(builtinFile("/etc/app.conf", v1)),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v1}),
		fake.Response{Err: errors.New("the script was cut")},
		inventory(builtinFile("/etc/app.conf", v2)),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v2}),
		evidenceResponse(clock.t.Add(2*time.Minute), ""),
	)
	tg := target("web-07", nil)
	runPass(t, h, tg, nil)
	clock.t = clock.t.Add(time.Minute)
	if r := runPass(t, h, tg, &v1alpha1.OutsideRun{Tool: "ansible", ID: "r-3", Phase: v1alpha1.RunBefore}); r.Generation != nil ||
		r.Result == v1alpha1.PassUnchanged || r.Result == v1alpha1.PassChanged {
		t.Fatalf("the pass before should have failed: %+v", r)
	}
	clock.t = clock.t.Add(time.Minute)
	r := runPass(t, h, tg, &v1alpha1.OutsideRun{Tool: "ansible", ID: "r-3", Phase: v1alpha1.RunAfter,
		Hints: []v1alpha1.RunHint{{Path: "/etc/app.conf", Note: "Deploy"}}})
	if r.Generation == nil {
		t.Fatalf("pass after = %+v", r)
	}
	if a := attributions(t, h, 1)["File//etc/app.conf"]; a.Confidence == v1alpha1.ConfidenceRun {
		t.Errorf("app.conf = %+v: attributed to a run whose pass before failed", a)
	}
}

// TestOutsideRunThatChangedNothing: no generation, but history lists the
// run with its pass and no seq, and the summary names it.
func TestOutsideRunThatChangedNothing(t *testing.T) {
	h := newBuiltinHarness(t)
	clock := &fakeClock{t: time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)}
	h.eng.now = clock.now
	v1 := []byte("level=1\n")
	h.host("web-07",
		inventory(builtinFile("/etc/app.conf", v1)),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v1}),
		inventory(builtinFile("/etc/app.conf", v1)),
		inventory(builtinFile("/etc/app.conf", v1)),
	)
	tg := target("web-07", nil)
	runPass(t, h, tg, nil)
	run := v1alpha1.OutsideRun{Tool: "ansible", ID: "r-4", Title: "site.yml", Unit: "task", Phase: v1alpha1.RunBefore}
	clock.t = clock.t.Add(time.Minute)
	runPass(t, h, tg, &run)
	run.Phase = v1alpha1.RunAfter
	clock.t = clock.t.Add(time.Minute)
	r := runPass(t, h, tg, &run)
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist.Generations) != 1 || len(hist.Runs) != 1 {
		t.Fatalf("generations %d, runs %+v", len(hist.Generations), hist.Runs)
	}
	got := hist.Runs[0]
	if got.PassID != r.PassID || got.Generation != nil || got.Result != v1alpha1.PassUnchanged ||
		got.Summary != "ansible run site.yml by tester: nothing changed" || got.Unit != "task" {
		t.Errorf("run = %+v", got)
	}
	sum, err := h.eng.Summary(t.Context(), SummaryInput{Since: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.Targets) != 1 || len(sum.Targets[0].Runs) != 1 || sum.Targets[0].Runs[0].Summary != got.Summary {
		t.Errorf("summary = %+v", sum.Targets)
	}
}

func TestHintNotes(t *testing.T) {
	hints := []v1alpha1.RunHint{
		{Path: "/etc/app", Note: "dir"}, {Path: "/etc/app.conf", Note: "file"},
		{Object: "Sysctl/vm.swappiness", Note: "sysctl"}, {Path: "/etc/app.conf", Note: ""},
	}
	for id, want := range map[string][]string{
		"File//etc/app.conf":        {"file"},
		"File//etc/app/x.conf":      {"dir"},
		"File//etc/apple":           nil,
		"Sysctl/vm.swappiness":      {"sysctl"},
		"Sysctl/vm.dirty_ratio":     nil,
		"Cron//etc/app/backup/abc1": {"dir"},
	} {
		got := hintNotes(hints, id)
		if !slices.Equal(got, want) {
			t.Errorf("%s: notes %q, want %q", id, got, want)
		}
	}
}

func TestOutsideRunValidate(t *testing.T) {
	ok := v1alpha1.OutsideRun{Tool: "ansible", ID: "r", Phase: v1alpha1.RunAfter,
		Hints: []v1alpha1.RunHint{{Path: "/etc/x", Note: "n"}}}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid run: %v", err)
	}
	for name, change := range map[string]func(*v1alpha1.OutsideRun){
		"tool":         func(r *v1alpha1.OutsideRun) { r.Tool = "Ansible" },
		"phase":        func(r *v1alpha1.OutsideRun) { r.Phase = "during" },
		"no id":        func(r *v1alpha1.OutsideRun) { r.ID = "" },
		"hints before": func(r *v1alpha1.OutsideRun) { r.Phase = v1alpha1.RunBefore },
		"both":         func(r *v1alpha1.OutsideRun) { r.Hints[0].Object = "File//etc/x" },
		"control":      func(r *v1alpha1.OutsideRun) { r.Title = "a\nb" },
		"long meta":    func(r *v1alpha1.OutsideRun) { r.Meta = map[string]string{"k": strings.Repeat("x", 600)} },
	} {
		r := ok
		r.Hints = slices.Clone(ok.Hints)
		change(&r)
		if err := r.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	h := newBuiltinHarness(t)
	if _, err := h.eng.Discover(t.Context(), DiscoverInput{Run: &v1alpha1.OutsideRun{Tool: "x", ID: "r", Phase: "now"}}); err == nil {
		t.Error("Discover accepted an invalid run")
	}
}

// sysctlStopped is a read in which the Sysctl kind did not finish and
// nothing else differs from the host's last state.
func sysctlStopped() fake.Response {
	return fake.Response{Stdout: testutil.Stream{
		Facts:      testutil.DebianFacts("web-07"),
		Objects:    []testutil.Object{builtinFile("/etc/app.conf", []byte("level=1\n"))},
		KindErrors: []testutil.KindError{{Kind: "Sysctl", Scope: "", Message: "stopped after 60s, the time limit per step"}},
	}.Bytes()}
}

// partialBeforeRun takes a first read, a pass before a run in which the
// Sysctl kind stops, and the pass after the run, which changes the file
// and, when sysctlChanged is set, the sysctl setting too.
func partialBeforeRun(t *testing.T, sysctlChanged bool) (v1alpha1.DiscoverResult, map[string]v1alpha1.Attribution) {
	t.Helper()
	h := newBuiltinHarness(t)
	clock := &fakeClock{t: time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)}
	h.eng.now = clock.now
	v1, v2 := []byte("level=1\n"), []byte("level=2\n")
	live := "60"
	if sysctlChanged {
		live = "10"
	}
	h.host("web-07",
		inventory(builtinFile("/etc/app.conf", v1), sysctl("vm.swappiness", "60")),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v1}),
		sysctlStopped(),
		inventory(builtinFile("/etc/app.conf", v2), sysctl("vm.swappiness", live)),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v2}),
		evidenceResponse(clock.t.Add(2*time.Minute), ""),
	)
	tg := target("web-07", nil)
	runPass(t, h, tg, nil)
	run := v1alpha1.OutsideRun{Tool: "ansible", ID: "r-5", Title: "site.yml", Unit: "task", Phase: v1alpha1.RunBefore}
	clock.t = clock.t.Add(time.Minute)
	before := runPass(t, h, tg, &run)
	if before.Result != v1alpha1.PassPartial || before.Generation != nil {
		t.Fatalf("pass before = %+v, want partial without a generation", before)
	}
	run.Phase = v1alpha1.RunAfter
	run.Hints = []v1alpha1.RunHint{{Path: "/etc/app.conf", Note: "Deploy"}}
	clock.t = clock.t.Add(time.Minute)
	r := runPass(t, h, tg, &run)
	if r.Generation == nil {
		t.Fatalf("pass after = %+v", r)
	}
	return r, attributions(t, h, *r.Generation)
}

// TestOutsideRunGapInAnotherKind: the pass before the run did not read
// Sysctl whole, but the run changed only a file: the change is the run's.
func TestOutsideRunGapInAnotherKind(t *testing.T) {
	r, got := partialBeforeRun(t, false)
	if a := got["File//etc/app.conf"]; a.Confidence != v1alpha1.ConfidenceRun || a.Run == nil {
		t.Errorf("app.conf = %+v, want it attributed to the run", a)
	}
	if c := r.Attribution; c == nil || c.Run != 1 {
		t.Errorf("result attribution = %+v, want 1 by the run", c)
	}
	if len(r.RunNotAttributedKinds) != 0 {
		t.Errorf("not attributed kinds = %v, want none", r.RunNotAttributedKinds)
	}
}

// TestOutsideRunGapInAChangedKind: the run changed a kind the pass before
// did not read whole: that kind's change is not the run's, and the result
// says which kind.
func TestOutsideRunGapInAChangedKind(t *testing.T) {
	r, got := partialBeforeRun(t, true)
	if a := got["File//etc/app.conf"]; a.Confidence != v1alpha1.ConfidenceRun {
		t.Errorf("app.conf = %+v, want it attributed to the run", a)
	}
	if a := got["Sysctl/vm.swappiness"]; a.Confidence == v1alpha1.ConfidenceRun || a.Run != nil {
		t.Errorf("vm.swappiness = %+v, want it attributed as any change", a)
	}
	if !slices.Equal(r.RunNotAttributedKinds, []string{"Sysctl"}) {
		t.Errorf("not attributed kinds = %v, want Sysctl", r.RunNotAttributedKinds)
	}
	if c := r.Attribution; c == nil || c.Run != 1 {
		t.Errorf("result attribution = %+v, want 1 by the run", c)
	}
}

func TestRunAttributionNoteNamesWhatIsLeft(t *testing.T) {
	c := &v1alpha1.AttributionCounts{Run: 1, Named: 1, Unknown: 1}
	got := runAttributionNote(c, nil)
	if !strings.Contains(got, "1 of 2 by the run") || !strings.Contains(got, "1 not attributed to it") {
		t.Errorf("note = %q", got)
	}
}

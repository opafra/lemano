// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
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
	run := v1alpha1.OutsideRun{Tool: "ansible", ID: "r-1", Title: "site.yml", Meta: map[string]string{"playbook": "site.yml"}}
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
		!strings.HasPrefix(gs.Summary, "ansible run site.yml") || !strings.HasSuffix(gs.Summary, "attributed to the run: 2, 1 named by it") {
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
	if a := attributions(t, h, 1)["File//etc/app.conf"]; a.Confidence == v1alpha1.ConfidenceRun || a.Run != nil {
		t.Errorf("app.conf = %+v, want it attributed as any change", a)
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

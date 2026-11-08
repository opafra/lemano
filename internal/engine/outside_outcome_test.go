// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/testutil"
)

// TestOutsideRunOutcome: how the run ended on the host is kept in the
// generation read after it, shown by history in the summary and as a field,
// and a run that failed puts the target in attention in the summary.
func TestOutsideRunOutcome(t *testing.T) {
	for _, tc := range []struct {
		outcome   string
		inSummary string
		attention bool
	}{
		{v1alpha1.RunOutcomeOK, "", false},
		{v1alpha1.RunOutcomeFailed, " (failed on the host)", true},
		{v1alpha1.RunOutcomeUnreachable, " (host unreachable during the run)", true},
		{"", "", false},
	} {
		t.Run("outcome "+tc.outcome, func(t *testing.T) {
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
			run := v1alpha1.OutsideRun{Tool: "ansible", ID: "r-1", Title: "site.yml", Unit: "task"}
			before := run
			before.Phase = v1alpha1.RunBefore
			clock.t = clock.t.Add(time.Minute)
			runPass(t, h, tg, &before)
			after := run
			after.Phase = v1alpha1.RunAfter
			after.Outcome = tc.outcome
			clock.t = clock.t.Add(time.Minute)
			if r := runPass(t, h, tg, &after); r.Generation == nil {
				t.Fatalf("pass after = %+v", r)
			}
			hist, err := h.eng.History(t.Context(), "web-07", false)
			if err != nil {
				t.Fatal(err)
			}
			gs := hist.Generations[1]
			if gs.Run == nil || gs.Run.Outcome != tc.outcome {
				t.Errorf("history run = %+v, want outcome %q", gs.Run, tc.outcome)
			}
			if got := strings.Contains(gs.Summary, "ansible run site.yml by tester"+tc.inSummary+":"); !got {
				t.Errorf("history summary = %q, want the run named%s", gs.Summary, tc.inSummary)
			}
			sum, err := h.eng.Summary(t.Context(), SummaryInput{Since: "24h"})
			if err != nil {
				t.Fatal(err)
			}
			if got := sum.Targets[0].State == v1alpha1.SummaryAttention; got != tc.attention {
				t.Errorf("summary state = %q, attention = %v, want %v", sum.Targets[0].State, got, tc.attention)
			}
		})
	}
}

// TestOutsideRunOutcomeWithoutGeneration: a run that failed and changed
// nothing writes no generation, and history and the summary still show
// how it ended, from the pass taken after it.
func TestOutsideRunOutcomeWithoutGeneration(t *testing.T) {
	for _, tc := range []struct {
		outcome   string
		inSummary string
		attention bool
	}{
		{v1alpha1.RunOutcomeOK, "ansible run site.yml by tester: nothing changed", false},
		{v1alpha1.RunOutcomeFailed, "ansible run site.yml by tester (failed on the host): nothing changed", true},
		{v1alpha1.RunOutcomeUnreachable, "ansible run site.yml by tester (host unreachable during the run): nothing changed", true},
		{"", "ansible run site.yml by tester: nothing changed", false},
	} {
		t.Run("outcome "+tc.outcome, func(t *testing.T) {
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
			run := v1alpha1.OutsideRun{Tool: "ansible", ID: "r-9", Title: "site.yml", Unit: "task", Phase: v1alpha1.RunBefore}
			clock.t = clock.t.Add(time.Minute)
			runPass(t, h, tg, &run)
			run.Phase, run.Outcome = v1alpha1.RunAfter, tc.outcome
			clock.t = clock.t.Add(time.Minute)
			if r := runPass(t, h, tg, &run); r.Generation != nil {
				t.Fatalf("the pass after wrote generation %d", *r.Generation)
			}
			hist, err := h.eng.History(t.Context(), "web-07", false)
			if err != nil {
				t.Fatal(err)
			}
			if len(hist.Runs) != 1 || hist.Runs[0].Outcome != tc.outcome || hist.Runs[0].Summary != tc.inSummary {
				t.Errorf("history runs = %+v, want outcome %q and summary %q", hist.Runs, tc.outcome, tc.inSummary)
			}
			sum, err := h.eng.Summary(t.Context(), SummaryInput{Since: "1h"})
			if err != nil {
				t.Fatal(err)
			}
			if got := sum.Targets[0].State == v1alpha1.SummaryAttention; got != tc.attention {
				t.Errorf("summary state = %q, attention = %v, want %v", sum.Targets[0].State, got, tc.attention)
			}
			if len(sum.Targets[0].Runs) != 1 || sum.Targets[0].Runs[0].Summary != tc.inSummary {
				t.Errorf("summary runs = %+v", sum.Targets[0].Runs)
			}
		})
	}
}

func TestOutsideRunOutcomeValidate(t *testing.T) {
	ok := v1alpha1.OutsideRun{Tool: "ansible", ID: "r", Phase: v1alpha1.RunAfter, Outcome: v1alpha1.RunOutcomeFailed}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid run: %v", err)
	}
	for name, change := range map[string]func(*v1alpha1.OutsideRun){
		"before the run": func(r *v1alpha1.OutsideRun) { r.Phase = v1alpha1.RunBefore },
		"unknown":        func(r *v1alpha1.OutsideRun) { r.Outcome = "broken" },
	} {
		r := ok
		change(&r)
		if err := r.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

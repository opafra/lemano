// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/targets"
)

func unfinishedCondition(t *testing.T, h *harness) (v1alpha1.Condition, bool) {
	t.Helper()
	tg, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if tg.Status == nil {
		return v1alpha1.Condition{}, false
	}
	for _, c := range tg.Status.Conditions {
		if c.Type == v1alpha1.ConditionUnfinishedTrial {
			return c, true
		}
	}
	return v1alpha1.Condition{}, false
}

// A trial folder left on the host with nothing to finish it (a reboot
// during the window) is never silent: the pass sets a condition that names
// the command to finish it, a revert is refused until then, and end-trial
// undoes it and clears the condition.
func TestUnfinishedTrialIsReportedAndEnded(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.set("/etc/hosts", "before\n", "0644")
	discoverSim(t, h)
	const id = "0123456789abcdef01234567"
	host.trial = &simTrial{id: id, files: maps.Clone(host.files), sysctls: maps.Clone(host.sysctls)}
	host.set("/etc/hosts", "after the reboot\n", "0644")
	host.unfinished = id
	if r := discoverSim(t, h); len(r.Errors) != 0 {
		t.Fatalf("pass errors: %+v", r.Errors)
	}

	c, ok := unfinishedCondition(t, h)
	if !ok || !strings.Contains(c.Message, "an unfinished trial was found") || !strings.Contains(c.Message, "lemano target end-trial web-07 --undo") {
		t.Fatalf("condition = %+v (present %v)", c, ok)
	}
	_, err := h.eng.Revert(t.Context(), RevertInput{Targets: []targets.Target{revertTarget()}, Request: v1alpha1.RevertRequest{Name: "web-07", To: 0}}, &prompts{approve: true})
	if err == nil || !strings.Contains(err.Error(), "unfinished trial") {
		t.Errorf("revert with an unfinished trial: %v, want refused", err)
	}
	if ae := APIError(err); ae.Reason != v1alpha1.ReasonUnfinishedTrial || ae.Details == nil || !slices.Equal(ae.Details.Trials, []string{id}) {
		t.Errorf("revert with an unfinished trial: error = %+v, want UnfinishedTrial naming %s", ae, id)
	}

	resp, err := h.eng.EndTrial(t.Context(), EndTrialInput{Targets: []targets.Target{revertTarget()}, Request: v1alpha1.EndTrialRequest{Name: "web-07", Undo: true}})
	if err != nil {
		t.Fatal(err)
	}
	host.unfinished = ""
	if resp.ID != id || resp.Result != v1alpha1.ResultApplied || host.undone != 1 {
		t.Errorf("end-trial = %+v, %d undos", resp, host.undone)
	}
	if got, _ := host.get("/etc/hosts"); string(got.content) != "before\n" {
		t.Errorf("the undo did not put the file back: %q", got.content)
	}
	discoverSim(t, h)
	if c, ok := unfinishedCondition(t, h); ok {
		t.Errorf("the condition stays: %+v", c)
	}
	_, err = h.eng.EndTrial(t.Context(), EndTrialInput{Targets: []targets.Target{revertTarget()}, Request: v1alpha1.EndTrialRequest{Name: "web-07", Keep: true}})
	if err == nil {
		t.Fatal("end-trial without an unfinished trial was accepted")
	}
	if ae := APIError(err); ae.Reason != v1alpha1.ReasonNoUnfinishedTrial || ae.Target != "web-07" || ae.Details != nil {
		t.Errorf("end-trial without an unfinished trial: error = %+v, want NoUnfinishedTrial", ae)
	}
}

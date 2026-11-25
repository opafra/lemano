// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/targets"
)

// A trial whose undo began and did not end is reported as an unfinished
// trial, with a message that says so; a revert is refused while it is on
// the host, and the condition changes when the same trial moves from one
// state to the other.
func TestFailedUndoIsReportedAsUnfinished(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.set("/etc/hosts", "before\n", "0644")
	discoverSim(t, h)
	const id = "0123456789abcdef01234567"

	host.unfinished = id
	discoverSim(t, h)
	c, ok := unfinishedCondition(t, h)
	if !ok || strings.Contains(c.Message, "did not finish") {
		t.Fatalf("a trial with no timer: condition = %+v (present %v)", c, ok)
	}

	host.failed = id
	discoverSim(t, h)
	c, ok = unfinishedCondition(t, h)
	if !ok || !strings.Contains(c.Message, "the undo of a trial did not finish") || !strings.Contains(c.Message, "lemano target end-trial web-07 --undo") {
		t.Fatalf("a trial whose undo failed: condition = %+v (present %v)", c, ok)
	}

	_, err := h.eng.Revert(t.Context(), RevertInput{Targets: []targets.Target{revertTarget()}, Request: v1alpha1.RevertRequest{Name: "web-07", To: 0}}, &prompts{approve: true})
	if ae := APIError(err); ae.Reason != v1alpha1.ReasonUnfinishedTrial || ae.Details == nil || !slices.Equal(ae.Details.Trials, []string{id}) {
		t.Errorf("revert with a failed undo on the host: error = %+v, want UnfinishedTrial naming %s", ae, id)
	}
}

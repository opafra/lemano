// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
)

// cutStep runs the write step, then loses its answers as a dropped
// connection would.
type cutStep struct{ *simStep }

func (s cutStep) Run(ctx context.Context, sess connector.Session, req WriteRequest, sudo connector.SudoMode) ([]WriteAnswer, error) {
	if _, err := s.simStep.Run(ctx, sess, req, sudo); err != nil {
		return nil, err
	}
	return nil, errors.New("connection lost")
}

// A write step cut off after the host armed its trial keeps the trial's
// ID: it is recorded as pending, and the operator is told how to end it.
func TestRevertTrialKeptWhenTheWriteStepIsCut(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.services["ssh"] = "/usr/lib/systemd/system/ssh.service"
	host.set("/etc/ssh/sshd_config", "PermitRootLogin no\n", "0644")
	discoverSim(t, h)
	host.set("/etc/ssh/sshd_config", "PermitRootLogin yes\n", "0644")
	discoverSim(t, h)
	h.eng.writeStep = cutStep{&simStep{}}
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, Trial: v1alpha1.TrialOn, Reloads: []string{"sshd"}}, &prompts{approve: true, keep: true})
	tr := resp.Trial
	if tr == nil || tr.ID == "" || tr.Outcome != v1alpha1.TrialPending || tr.ConfirmError == nil {
		t.Fatalf("trial = %+v, want pending with its ID and an error", tr)
	}
	if msg := tr.ConfirmError.Message; !strings.Contains(msg, "lemano target end-trial web-07 --undo") {
		t.Errorf("error = %q, want the command that ends the trial", msg)
	}
	if host.trial == nil || host.trial.id != tr.ID {
		t.Errorf("trial on the host %+v, want %s", host.trial, tr.ID)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if last := hist.Generations[len(hist.Generations)-1]; last.Trigger != "trial" {
		t.Errorf("last generation's trigger = %s, want trial", last.Trigger)
	}
}

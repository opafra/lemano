// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A trial the host times with at runs its undo later than the window:
// the time the engine stores and prints is the one the host gave, and a
// host that gives none leaves the end of the window.
func TestRevertTrialExpiresWhenTheHostSays(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   int
		want time.Duration
	}{
		{"the host gave a time", 7 * 60, 7 * time.Minute},
		{"the host gave none", 0, 5 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, host, _ := newRevertHarness(t)
			clock := &fakeClock{t: time.Now().Truncate(time.Second)}
			h.eng.now = clock.now
			host.set("/etc/ssh/sshd_config", "PermitRootLogin no\n", "0644")
			discoverSim(t, h)
			host.set("/etc/ssh/sshd_config", "PermitRootLogin yes\n", "0644")
			discoverSim(t, h)
			host.atUndo = tc.at
			start := clock.t
			p := &prompts{approve: true, keep: true}
			resp := h.revert(t, v1alpha1.RevertRequest{To: 0, TrialWindow: "5m", Trial: v1alpha1.TrialOn}, p)
			if resp.Trial == nil {
				t.Fatalf("no trial: %+v", resp)
			}
			if want := start.Add(tc.want).UTC(); !resp.Trial.ExpiresAt.Equal(want) {
				t.Errorf("ExpiresAt = %s, want %s", resp.Trial.ExpiresAt, want)
			}
			if len(p.trials) != 1 || !p.trials[0].ExpiresAt.Equal(start.Add(tc.want).UTC()) {
				t.Errorf("the question about keeping the trial showed %+v", p.trials)
			}
			hist, _ := h.eng.History(t.Context(), "web-07", false)
			for _, g := range hist.Generations {
				if g.Trial != nil && !g.Trial.ExpiresAt.Equal(start.Add(tc.want).UTC()) {
					t.Errorf("the stored trial expires at %s, want %s", g.Trial.ExpiresAt, start.Add(tc.want).UTC())
				}
			}
		})
	}
}

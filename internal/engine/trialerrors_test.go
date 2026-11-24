// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/exitcode"
)

// Each refusal is its own reason with its facts as data, the message is
// kept for people, and the exit code is the one of an invalid request.
func TestTrialRefusalsAreTyped(t *testing.T) {
	ends := time.Date(2026, 11, 24, 10, 5, 0, 0, time.FixedZone("x", 3600))
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"pending", &trialPendingError{target: "web-07", generation: 4, endsAt: ends},
			`{"reason":"TrialPending","message":"invalid request: a trial on web-07 (generation 4) is not confirmed; the host undoes it at 2026-11-24T09:05:00Z. Run lemano discover web-07 after that, then revert again","target":"web-07","details":{"generation":4,"endsAt":"2026-11-24T09:05:00Z"}}`},
		{"unfinished", &unfinishedTrialError{target: "web-07", ids: []string{"a1", "b2"}},
			`{"reason":"UnfinishedTrial","message":"invalid request: an unfinished trial is on web-07 (a1 b2); finish it first with: lemano target end-trial web-07 --undo or --keep","target":"web-07","details":{"trials":["a1","b2"]}}`},
		{"several to end", &unfinishedTrialError{target: "web-07", ids: []string{"a1", "b2"}, endTrial: true},
			`{"reason":"UnfinishedTrial","message":"invalid request: target web-07 has several unfinished trials (a1 b2): name one with --trial","target":"web-07","details":{"trials":["a1","b2"]}}`},
		{"none", &noUnfinishedTrialError{target: "web-07"},
			`{"reason":"NoUnfinishedTrial","message":"invalid request: target web-07 has no unfinished trial; discover it first if one was left on the host","target":"web-07"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wrapped := fmt.Errorf("revert: %w", tt.err)
			if !errors.Is(wrapped, ErrInvalid) {
				t.Error("the refusal is not an invalid request")
			}
			ae := APIError(wrapped)
			got, err := json.Marshal(ae)
			if err != nil {
				t.Fatal(err)
			}
			// The message of the wrapped form carries the wrapper; the
			// shape is compared on the bare error.
			bare, _ := json.Marshal(APIError(tt.err))
			if diff := cmp.Diff(tt.want, string(bare)); diff != "" {
				t.Errorf("JSON error (-want +got):\n%s", diff)
			}
			if ae.Reason != APIError(tt.err).Reason {
				t.Errorf("a wrapped refusal has reason %s, the bare one %s (%s)", ae.Reason, APIError(tt.err).Reason, got)
			}
			if code := exitcode.ForReason(ae.Reason); code != exitcode.Usage {
				t.Errorf("exit code = %d, want %d: the code of an invalid request", code, exitcode.Usage)
			}
		})
	}
	if ae := APIError(invalidf("a trial window cannot be given without a trial")); ae.Reason != v1alpha1.ReasonInvalid || ae.Details != nil {
		t.Errorf("another invalid request = %+v", ae)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

// The JSON field names are what -o json prints: a change here is a change
// of the API.
func TestTargetJSON(t *testing.T) {
	seen := time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
	tgt := Target{
		TypeMeta: TypeMeta{APIVersion: APIVersion, Kind: KindTarget},
		Metadata: ObjectMeta{Name: "web-07", Labels: map[string]string{"role": "web"}},
		Spec: TargetSpec{Connector: ConnectorSpec{
			Type: "ssh", Host: "10.0.4.17", Port: 22, User: "lemano", Credential: "agent",
			Timeouts: Timeouts{Connect: "10s", Command: "1m0s", Pass: "10m0s"},
		}},
		Status: &TargetStatus{
			TargetUID:  "019a4b2c-7e10-7c4d-9a51-3f0e2b6d8c11",
			Identity:   &Identity{MachineAppID: "3d50e939-717c-4e54-89bc-a853ca72aff7"},
			LastPass:   &PassSummary{ID: "pass-x", StartedAt: seen, Result: PassUnchanged},
			Conditions: []Condition{},
		},
	}
	got, err := json.Marshal(tgt)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"apiVersion":"lemano.dev/v1alpha1","kind":"Target",` +
		`"metadata":{"name":"web-07","labels":{"role":"web"}},` +
		`"spec":{"connector":{"type":"ssh","host":"10.0.4.17","port":22,"user":"lemano","credential":"agent",` +
		`"timeouts":{"connect":"10s","command":"1m0s","pass":"10m0s"}}},` +
		`"status":{"targetUid":"019a4b2c-7e10-7c4d-9a51-3f0e2b6d8c11","identity":{"machineAppId":"3d50e939-717c-4e54-89bc-a853ca72aff7"},` +
		`"lastPass":{"id":"pass-x","startedAt":"2026-11-04T09:12:20Z","result":"unchanged"},"conditions":[]}}`
	if diff := cmp.Diff(want, string(got)); diff != "" {
		t.Errorf("Target JSON (-want +got):\n%s", diff)
	}
}

func TestReasonOf(t *testing.T) {
	held := &Error{Reason: ReasonLockHeld, Message: "web-07 is locked"}
	tests := []struct {
		name string
		err  error
		want Reason
	}{
		{"nil", nil, ""},
		{"direct", held, ReasonLockHeld},
		{"wrapped", fmt.Errorf("discover: %w", held), ReasonLockHeld},
		{"plain", errors.New("boom"), ReasonInternal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ReasonOf(tt.err); got != tt.want {
				t.Errorf("ReasonOf(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestPutTargetKeepsIdentityAndUID(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	in := Target{
		Name:          "web-07",
		Spec:          json.RawMessage(`{"connector":{"type":"ssh","host":"web-07.example.net"}}`),
		MachineAppID:  "3d50e939-717c-4e54-89bc-a853ca72aff7",
		HostKeySHA256: "SHA256:Qx3",
		UID:           testUID,
	}
	if err := s.PutTarget(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := s.Target(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if got.UID != testUID || got.MachineAppID != in.MachineAppID || got.HostKeySHA256 != in.HostKeySHA256 {
		t.Errorf("stored target = %+v", got)
	}

	// A new life replaces the UID.
	in.UID = "019a4b2c-0000-7000-8000-0000000000bb"
	if err := s.PutTarget(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err = s.Target(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if got.UID != in.UID {
		t.Errorf("UID = %q, want %q", got.UID, in.UID)
	}

	// A target that was never discovered has no UID.
	putTestTarget(t, s, "db-01")
	got, err = s.Target(ctx, "db-01")
	if err != nil {
		t.Fatal(err)
	}
	if got.UID != "" {
		t.Errorf("UID of a new target = %q, want empty", got.UID)
	}
}

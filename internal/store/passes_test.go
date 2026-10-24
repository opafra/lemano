// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/google/go-cmp/cmp"
)

// testPass returns a pass of target with a fresh pass ID.
func testPass(target string, result PassResult, started time.Time) Pass {
	return Pass{
		ID:        "pass-" + uuid.NewV7().String(),
		Target:    target,
		Run:       "run-" + uuid.NewV7().String(),
		StartedAt: started,
		Duration:  2300 * time.Millisecond,
		Result:    result,
	}
}

func TestRecordPassRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")

	uptime := int64(1209600)
	unchanged := testPass("web-07", PassUnchanged, testTime)
	unchanged.Privilege = PrivilegeRoot
	unchanged.BootAppID = "6e0d91f4-1b0c-4c9e-9d6a-3f1f2a7c9b10"
	unchanged.UptimeSeconds = &uptime

	rebooted := testPass("web-07", PassUnchanged, testTime.Add(2*time.Hour))
	rebooted.Rebooted = true
	rebooted.BootAppID = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	short := int64(42)
	rebooted.UptimeSeconds = &short

	unreachable := testPass("web-07", PassUnreachable, testTime.Add(time.Hour))
	unreachable.Run = ""
	unreachable.Duration = 10 * time.Second
	unreachable.Errors = []PassError{{Kind: "connection", Scope: "web-07.example.net:22", Message: "dial tcp: i/o timeout"}}

	partial := testPass("web-07", PassPartial, testTime.Add(3*time.Hour))
	partial.Privilege = PrivilegeUser
	partial.KindsFailed = []string{"FirewallRule"}
	partial.Errors = []PassError{{Kind: "FirewallRule", Scope: "nft", Message: "nft: command not found"}}

	for _, p := range []Pass{unchanged, rebooted, unreachable, partial} {
		if err := s.RecordPass(ctx, p); err != nil {
			t.Fatalf("RecordPass(%s): %v", p.Result, err)
		}
	}

	// Read back in start order, with empty lists rather than nil.
	want := []Pass{unchanged, unreachable, rebooted, partial}
	for i := range want {
		if want[i].KindsFailed == nil {
			want[i].KindsFailed = []string{}
		}
		if want[i].Errors == nil {
			want[i].Errors = []PassError{}
		}
	}
	got, err := s.Passes(ctx, "web-07", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("passes (-want +got):\n%s", diff)
	}

	since, err := s.Passes(ctx, "web-07", testTime.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want[2:], since); diff != "" {
		t.Errorf("passes since two hours (-want +got):\n%s", diff)
	}

	latest, err := s.LatestPass(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(want[3], latest); diff != "" {
		t.Errorf("latest pass (-want +got):\n%s", diff)
	}
}

func TestPassTimesToTheMillisecond(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	p := testPass("web-07", PassUnchanged, testTime.Add(123456789*time.Nanosecond).In(time.FixedZone("CET", 3600)))
	p.Duration = 1500*time.Millisecond + 999*time.Microsecond
	if err := s.RecordPass(ctx, p); err != nil {
		t.Fatal(err)
	}
	got, err := s.LatestPass(ctx, "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if want := testTime.Add(123 * time.Millisecond); !got.StartedAt.Equal(want) || got.StartedAt.Location() != time.UTC {
		t.Errorf("StartedAt = %v, want %v in UTC", got.StartedAt, want)
	}
	if got.Duration != 1500*time.Millisecond {
		t.Errorf("Duration = %v, want 1.5s", got.Duration)
	}
}

func TestRecordPassRejects(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	negative := int64(-1)
	seq := int64(0)
	tests := []struct {
		name   string
		modify func(p *Pass)
		want   error
	}{
		{"no id", func(p *Pass) { p.ID = "" }, ErrInvalid},
		{"no target", func(p *Pass) { p.Target = "" }, ErrInvalid},
		{"no start", func(p *Pass) { p.StartedAt = time.Time{} }, ErrInvalid},
		{"negative duration", func(p *Pass) { p.Duration = -time.Second }, ErrInvalid},
		{"unknown result", func(p *Pass) { p.Result = "complete" }, ErrInvalid},
		{"unknown privilege", func(p *Pass) { p.Privilege = "admin" }, ErrInvalid},
		{"negative uptime", func(p *Pass) { p.UptimeSeconds = &negative }, ErrInvalid},
		{"generation set", func(p *Pass) { p.Generation = &seq }, ErrInvalid},
		{"unknown target", func(p *Pass) { p.Target = "nowhere" }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := testPass("web-07", PassUnchanged, testTime)
			tt.modify(&p)
			err := s.RecordPass(ctx, p)
			if err == nil {
				t.Fatal("RecordPass accepted it")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}

	p := testPass("web-07", PassUnchanged, testTime)
	if err := s.RecordPass(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordPass(ctx, p); err == nil {
		t.Error("a second pass with the same ID was accepted")
	}
}

func TestLatestPassNotFound(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.LatestPass(context.Background(), "web-07"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

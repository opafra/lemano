// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"testing"
	"time"
)

// The outcome of a run is kept on the pass taken after it, and read back.
func TestPassOutsideOutcome(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	if err := s.PutTarget(ctx, Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	outcomes := []string{"ok", "failed", "unreachable", ""}
	for i, o := range outcomes {
		p := Pass{ID: "pass-" + string(rune('a'+i)), Target: "web", StartedAt: start.Add(time.Duration(i) * time.Minute),
			Result: PassUnchanged, KindsFailed: []string{}, Errors: []PassError{},
			OutsideRun: "run-1", OutsidePhase: OutsideAfter, OutsideOutcome: o}
		if err := s.RecordPass(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	passes, err := s.Passes(ctx, "web", time.Time{})
	if err != nil || len(passes) != len(outcomes) {
		t.Fatalf("Passes = %v, %v", passes, err)
	}
	for i, want := range outcomes {
		if passes[i].OutsideOutcome != want {
			t.Errorf("pass %d: outcome %q, want %q", i, passes[i].OutsideOutcome, want)
		}
	}
}

// The column takes the three outcomes and nothing else.
func TestPassOutsideOutcomeIsChecked(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	if err := s.PutTarget(ctx, Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	p := Pass{ID: "pass-a", Target: "web", StartedAt: time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC),
		Result: PassUnchanged, KindsFailed: []string{}, Errors: []PassError{}, OutsideOutcome: "broken"}
	if err := s.RecordPass(ctx, p); err == nil {
		t.Error("an unknown outcome was stored")
	}
}

// A store of schema version 8, from before the column, migrates to the
// current version and keeps its passes, with no outcome.
func TestMigrateOutsideOutcome(t *testing.T) {
	ctx := t.Context()
	s := newTestStore(t)
	migrations := embeddedMigrations(t)
	if len(migrations) < 9 || migrations[8].version != 9 {
		t.Fatalf("migration 9 is not the outcome's: %d migrations", len(migrations))
	}
	// Take the store back to version 8: no column, and a pass in it.
	if err := s.PutTarget(ctx, Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordPass(ctx, Pass{ID: "pass-a", Target: "web", StartedAt: time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC),
		Result: PassUnchanged, KindsFailed: []string{}, Errors: []PassError{}}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"ALTER TABLE passes DROP COLUMN outside_outcome", "PRAGMA user_version = 8"} {
		if _, err := s.writer.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	applied, err := migrate(ctx, s.writer, migrations[:9])
	if err != nil || applied != 1 {
		t.Fatalf("migrate: applied %d, %v; want 1, nil", applied, err)
	}
	if v, _ := schemaSnapshot(t, s); v != 9 {
		t.Errorf("schema version = %d, want 9", v)
	}
	p, err := s.LatestPass(ctx, "web")
	if err != nil || p.ID != "pass-a" || p.OutsideOutcome != "" {
		t.Errorf("LatestPass = %+v, %v", p, err)
	}
}

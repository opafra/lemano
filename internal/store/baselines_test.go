// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/opafra/lemano/internal/crypto"
)

func TestBaseline(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")

	if _, err := s.Baseline(ctx, "web-07"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Baseline before any is set: err = %v, want ErrNotFound", err)
	}
	g0 := mustAppend(t, s, testGeneration("web-07", "web-07", nil))
	g1 := mustAppend(t, s, testGeneration("web-07", "web-07b", nil))

	got, err := s.SetBaseline(ctx, Baseline{Target: "web-07", Seq: 0, Hash: g0.Hash, SetBy: "alice"})
	if err != nil {
		t.Fatalf("SetBaseline(0): %v", err)
	}
	if got.SetAt.IsZero() || got.Seq != 0 || got.Hash != g0.Hash {
		t.Errorf("SetBaseline(0) = %+v, want generation 0 with a time", got)
	}
	read, err := s.Baseline(ctx, "web-07")
	if err != nil {
		t.Fatalf("Baseline: %v", err)
	}
	if read != got {
		t.Errorf("Baseline = %+v, want %+v", read, got)
	}

	// A new baseline replaces the old one; the user may be unknown.
	if _, err := s.SetBaseline(ctx, Baseline{Target: "web-07", Seq: 1, Hash: g1.Hash}); err != nil {
		t.Fatalf("SetBaseline(1): %v", err)
	}
	read, err = s.Baseline(ctx, "web-07")
	if err != nil || read.Seq != 1 || read.Hash != g1.Hash || read.SetBy != "" {
		t.Errorf("Baseline after replacing = %+v, %v; want generation 1, no user", read, err)
	}

	for _, tc := range []struct {
		name string
		b    Baseline
		want error
	}{
		{"no such generation", Baseline{Target: "web-07", Seq: 5, Hash: g1.Hash}, ErrNotFound},
		{"no such target", Baseline{Target: "db-01", Seq: 0, Hash: g0.Hash}, ErrNotFound},
		{"another generation's hash", Baseline{Target: "web-07", Seq: 0, Hash: g1.Hash}, ErrInvalid},
		{"no hash", Baseline{Target: "web-07", Seq: 0}, ErrInvalid},
		{"negative number", Baseline{Target: "web-07", Seq: -1, Hash: g0.Hash}, ErrInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.SetBaseline(ctx, tc.b); !errors.Is(err, tc.want) {
				t.Errorf("SetBaseline(%+v): err = %v, want %v", tc.b, err, tc.want)
			}
		})
	}
	if read, err := s.Baseline(ctx, "web-07"); err != nil || read.Seq != 1 {
		t.Errorf("a refused SetBaseline changed the baseline: %+v, %v", read, err)
	}
}

// TestBaselineMismatch: a pointer edited behind the store's back to a hash
// its generation does not have is reported, not followed.
func TestBaselineMismatch(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	g0 := mustAppend(t, s, testGeneration("web-07", "web-07", nil))
	g1 := mustAppend(t, s, testGeneration("web-07", "web-07b", nil))
	if _, err := s.SetBaseline(ctx, Baseline{Target: "web-07", Seq: 0, Hash: g0.Hash}); err != nil {
		t.Fatal(err)
	}
	rawExec(t, s, "UPDATE baselines SET hash = ? WHERE target = 'web-07'", g1.Hash.String())
	if _, err := s.Baseline(ctx, "web-07"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("Baseline with a mismatched hash: err = %v, want ErrCorrupt", err)
	}
}

// TestMigrateStoreAtVersion1 opens a store made with the first schema
// only, as an earlier release writes it, holding a target and a
// generation: opening it applies the baselines migration, keeps the data,
// and a baseline can then be set.
func TestMigrateStoreAtVersion1(t *testing.T) {
	ctx := context.Background()
	keys := testKeys(t)
	path := filepath.Join(t.TempDir(), "lemano.db")
	all := embeddedMigrations(t)
	if len(all) < 2 || all[1].name != "0002_baselines.sql" {
		t.Fatalf("embedded migrations = %d, want 0002_baselines.sql second", len(all))
	}

	// A store at schema version 1.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: a file in the test's own temporary directory
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	keyring, err := crypto.NewKeyring(ctx, keys.Provider)
	if err != nil {
		t.Fatal(err)
	}
	old, err := openPools(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.initialise(ctx, all[:1], keyring); err != nil {
		t.Fatalf("initialise at version 1: %v", err)
	}
	putTestTarget(t, old, "web-07")
	g0 := mustAppend(t, old, testGeneration("web-07", "web-07", nil))
	if v, schema := schemaSnapshot(t, old); v != 1 || containsPrefix(schema, "table baselines: ") {
		t.Fatalf("the old store is at version %d with schema %v, want version 1 without baselines", v, schema)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, path, keys)
	if err != nil {
		t.Fatalf("Open a version 1 store: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	v, schema := schemaSnapshot(t, s)
	if v != SchemaVersion() || !containsPrefix(schema, "table baselines: ") {
		t.Fatalf("after Open: version %d, schema %v; want version %d with baselines", v, schema, SchemaVersion())
	}
	g, err := s.Generation(ctx, "web-07", 0)
	if err != nil || g.Hash != g0.Hash {
		t.Fatalf("generation 0 after the migration: %v, hash %s; want %s", err, g.Hash, g0.Hash)
	}
	if _, err := s.SetBaseline(ctx, Baseline{Target: "web-07", Seq: 0, Hash: g0.Hash}); err != nil {
		t.Errorf("SetBaseline on the migrated store: %v", err)
	}
	if r, err := s.Verify(ctx, "web-07"); err != nil || !r.OK() {
		t.Errorf("Verify after the migration: %+v, %v", r, err)
	}
}

func TestBaselineObjects(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	g0 := mustAppend(t, s, testGeneration("web-07", "web-07", nil))
	mustAppend(t, s, testGeneration("web-07", "web-07b", nil))

	if err := s.AcceptBaselineObjects(ctx, "web-07", []BaselineObject{{Object: "Sysctl/a", Seq: 1, Present: true}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("accepting without a baseline: err = %v, want ErrNotFound", err)
	}
	if _, err := s.SetBaseline(ctx, Baseline{Target: "web-07", Seq: 0, Hash: g0.Hash}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.BaselineObjects(ctx, "web-07"); err != nil || len(got) != 0 {
		t.Fatalf("BaselineObjects of a fresh baseline = %v, %v; want none", got, err)
	}
	if err := s.AcceptBaselineObjects(ctx, "web-07", []BaselineObject{
		{Object: "Sysctl/b", Seq: 1, Present: false}, {Object: "Sysctl/a", Seq: 1, Present: true}}); err != nil {
		t.Fatalf("AcceptBaselineObjects: %v", err)
	}
	want := []BaselineObject{{Object: "Sysctl/a", Seq: 1, Present: true}, {Object: "Sysctl/b", Seq: 1}}
	if got, err := s.BaselineObjects(ctx, "web-07"); err != nil || !slices.Equal(got, want) {
		t.Errorf("BaselineObjects = %v, %v; want %v", got, err, want)
	}
	// Accepting an object again replaces its acceptance.
	if err := s.AcceptBaselineObjects(ctx, "web-07", []BaselineObject{{Object: "Sysctl/a", Seq: 0, Present: true}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.BaselineObjects(ctx, "web-07"); got[0].Seq != 0 {
		t.Errorf("a second acceptance did not replace the first: %v", got)
	}
	// A refused batch changes nothing.
	err := s.AcceptBaselineObjects(ctx, "web-07", []BaselineObject{{Object: "Sysctl/c", Seq: 1, Present: true}, {Object: "Sysctl/d", Seq: 9, Present: true}})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("accepting from a missing generation: err = %v, want ErrNotFound", err)
	}
	if got, _ := s.BaselineObjects(ctx, "web-07"); len(got) != 2 {
		t.Errorf("a refused batch left %v", got)
	}
	// Moving the baseline as a whole clears them, even to the same
	// generation.
	if _, err := s.SetBaseline(ctx, Baseline{Target: "web-07", Seq: 0, Hash: g0.Hash}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.BaselineObjects(ctx, "web-07"); err != nil || len(got) != 0 {
		t.Errorf("BaselineObjects after moving the baseline = %v, %v; want none", got, err)
	}
}

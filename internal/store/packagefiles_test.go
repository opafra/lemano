// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestPackageFiles(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	if _, err := s.PackageFiles(ctx, "web"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no table yet: err = %v, want ErrNotFound", err)
	}
	if err := s.PutPackageFiles(ctx, PackageFiles{Target: "web", Table: []byte("t")}); err == nil {
		t.Fatal("a table for a target that does not exist was stored")
	}
	for _, name := range []string{"web", "db"} {
		if err := s.PutTarget(ctx, Target{Name: name, Spec: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	full := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	if err := s.PutPackageFiles(ctx, PackageFiles{Target: "web", Table: []byte("first /usr/bin/secret-name")}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPackageFiles(ctx, PackageFiles{Target: "web", Table: []byte("second"), FullCheckAt: full}); err != nil {
		t.Fatal(err)
	}
	got, err := s.PackageFiles(ctx, "web")
	if err != nil || string(got.Table) != "second" || !got.FullCheckAt.Equal(full) {
		t.Fatalf("PackageFiles = %q at %v, %v; want the second table, full check at %v", got.Table, got.FullCheckAt, err, full)
	}

	// The table is sealed under the target's name: moved to another
	// target's row, it does not open.
	if _, err := s.writer.ExecContext(ctx,
		"INSERT INTO package_files (target, sealed, updated_at) SELECT 'db', sealed, updated_at FROM package_files WHERE target = 'web'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PackageFiles(ctx, "db"); err == nil {
		t.Error("a table moved to another target opened")
	}
	var sealed []byte
	if err := s.reader.QueryRowContext(ctx, "SELECT sealed FROM package_files WHERE target = 'web'").Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("second")) {
		t.Error("the table is stored in the clear")
	}
}

func TestPassPackageCheck(t *testing.T) {
	s := newTestStore(t)
	ctx := t.Context()
	if err := s.PutTarget(ctx, Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	for i, c := range []PackageCheck{PackageCheckFull, PackageCheckFast, PackageCheckOff, ""} {
		p := Pass{ID: "pass-" + string(rune('a'+i)), Target: "web", StartedAt: start.Add(time.Duration(i) * time.Minute),
			Result: PassUnchanged, PackageCheck: c, KindsFailed: []string{}, Errors: []PassError{}}
		if err := s.RecordPass(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	passes, err := s.Passes(ctx, "web", time.Time{})
	if err != nil || len(passes) != 4 {
		t.Fatalf("Passes = %v, %v", passes, err)
	}
	for i, want := range []PackageCheck{PackageCheckFull, PackageCheckFast, PackageCheckOff, ""} {
		if passes[i].PackageCheck != want {
			t.Errorf("pass %d: package check %q, want %q", i, passes[i].PackageCheck, want)
		}
	}
}

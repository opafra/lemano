// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
)

// listing builds a package files listing as the script prints it.
func listing(scanned string, lines ...string) []byte {
	return []byte("T\t" + scanned + "\nA\tdebian\n" + strings.Join(lines, "\n") + "\n")
}

func mustTable(t *testing.T, b []byte) *packageTable {
	t.Helper()
	tab, err := parsePackageListing(b)
	if err != nil {
		t.Fatal(err)
	}
	return tab
}

// stat is an S line: size, mtime, ctime, inode for path.
func stat(path, size, mtime, ctime, inode string) string {
	return "S\tf\t" + size + "\t" + mtime + "\t" + ctime + "\t" + inode + "\t644\t0\t0\t" + path
}

func TestPackageSuspects(t *testing.T) {
	prev := mustTable(t, listing("1700000100.000000000",
		stat("/usr/bin/a", "10", "1600000000.0000000000", "1600000000.0000000000", "1"),
		stat("/usr/bin/b", "10", "1600000000.0000000000", "1600000000.0000000000", "2"),
		stat("/usr/bin/c", "10", "1600000000.0000000000", "1600000000.0000000000", "3"),
		stat("/usr/bin/d", "10", "1600000000.0000000000", "1600000000.0000000000", "4"),
		stat("/usr/bin/e", "10", "1600000000.0000000000", "1600000000.0000000000", "5"),
		stat("/usr/bin/flagged", "10", "1600000000.0000000000", "1600000000.0000000000", "6"),
		"X\t/usr/share/doc/gone",
	))
	prev.flagged["/usr/bin/flagged"] = true
	cur := mustTable(t, listing("1700000200.000000000",
		stat("/usr/bin/a", "10", "1600000000.0000000000", "1600000000.0000000000", "1"), // unchanged
		stat("/usr/bin/b", "11", "1600000000.0000000000", "1600000000.0000000000", "2"), // size
		stat("/usr/bin/c", "10", "1600000000.0000000000", "1700000150.0000000000", "3"), // ctime only: mtime set back
		stat("/usr/bin/d", "10", "1600000000.0000000000", "1600000000.0000000000", "9"), // inode: replaced
		"X\t/usr/bin/e", // deleted
		stat("/usr/bin/flagged", "10", "1600000000.0000000000", "1600000000.0000000000", "6"),
		stat("/usr/bin/new", "10", "1600000000.0000000000", "1600000000.0000000000", "7"), // installed
		"X\t/usr/share/doc/gone", // still absent: not a change
	))
	got := packageSuspects(prev, cur, nil)
	want := []string{"/usr/bin/b", "/usr/bin/c", "/usr/bin/d", "/usr/bin/e", "/usr/bin/flagged", "/usr/bin/new"}
	if !slices.Equal(got, want) {
		t.Errorf("suspects = %v, want %v", got, want)
	}
}

func TestPackageSuspectsRacy(t *testing.T) {
	// /usr/bin/r changed half a second before the previous listing: a
	// change right after it could have kept the same times, so it is
	// checked again although nothing in its metadata changed.
	line := stat("/usr/bin/r", "10", "1700000099.5000000000", "1700000099.5000000000", "1")
	old := stat("/usr/bin/o", "10", "1700000090.0000000000", "1700000090.0000000000", "2")
	prev := mustTable(t, listing("1700000100.000000000", line, old))
	cur := mustTable(t, listing("1700000200.000000000", line, old))
	if got := packageSuspects(prev, cur, nil); !slices.Equal(got, []string{"/usr/bin/r"}) {
		t.Errorf("suspects = %v, want only the racy entry", got)
	}
	if !racy(prev.entries["/usr/bin/r"], 1700000100e9) || racy(prev.entries["/usr/bin/o"], 1700000100e9) {
		t.Error("racy: wrong verdict")
	}
}

func TestPackageSuspectsFirstListing(t *testing.T) {
	cur := mustTable(t, listing("1700000200.0",
		stat("/etc/default/ssh", "10", "1.0", "1.0", "1"),
		stat("/usr/bin/a", "10", "1.0", "1.0", "2"),
		stat("/srv/app/conf", "10", "1.0", "1.0", "3"),
		"X\t/etc/gone",
	))
	got := packageSuspects(nil, cur, []string{"/etc", "/srv/app"})
	if !slices.Equal(got, []string{"/etc/default/ssh", "/srv/app/conf"}) {
		t.Errorf("suspects = %v, want the files under the walked places", got)
	}
}

func TestPackageTableRoundTrip(t *testing.T) {
	tab := mustTable(t, listing("1700000100.5",
		stat("/usr/bin/a b", "10", "1.0", "2.0", "1"), "X\t/usr/x"))
	tab.flagged["/usr/bin/a b"] = true
	b, err := tab.encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodePackageTable(b)
	if err != nil {
		t.Fatal(err)
	}
	if back.scanned != tab.scanned || back.adapter != "debian" || !back.flagged["/usr/bin/a b"] ||
		back.entries["/usr/bin/a b"] != tab.entries["/usr/bin/a b"] || back.entries["/usr/x"] != absentEntry {
		t.Errorf("round trip lost data: %+v", back)
	}
	if _, err := decodePackageTable([]byte("not gzip")); !errors.Is(err, store.ErrCorrupt) {
		t.Errorf("garbage: err = %v, want ErrCorrupt", err)
	}
}

func TestFullCheckDue(t *testing.T) {
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	for _, c := range []struct {
		name           string
		outside, asked bool
		last           time.Time
		want           bool
	}{
		{"never ran", false, false, time.Time{}, true},
		{"ran an hour ago", false, false, now.Add(-time.Hour), false},
		{"interval passed", false, false, now.Add(-day), true},
		{"asked", false, true, now.Add(-time.Hour), true},
		{"outside run, never ran", true, false, time.Time{}, false},
		{"outside run, due", true, false, now.Add(-2 * day), false},
		{"outside run, asked", true, true, now.Add(-2 * day), false},
	} {
		if got := fullCheckDue(c.outside, c.asked, c.last, now, day); got != c.want {
			t.Errorf("%s: due = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestInventoryEnv(t *testing.T) {
	for _, c := range []struct {
		pc   *packageCheck
		mode string
		n    int
	}{
		{nil, "full", 0},
		{&packageCheck{mode: store.PackageCheckFull}, "full", 0},
		{&packageCheck{mode: store.PackageCheckFast, paths: []string{"/usr/bin/a"}}, "fast", 1},
		{&packageCheck{mode: store.PackageCheckFast, off: true}, "off", 0},
	} {
		mode, paths := c.pc.inventoryEnv()
		if mode != c.mode || len(paths) != c.n {
			t.Errorf("%+v: env = %s %v", c.pc, mode, paths)
		}
	}
}

// TestKeepPackageFiles: the table is replaced only when the File kind
// read the host and its check ran whole; a failed pass keeps the stored
// one, so the files it did not check are checked by the next pass.
func TestKeepPackageFiles(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := h.store.PutTarget(ctx, store.Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	p := &pass{e: h.eng, target: target("web", nil), start: time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)}
	first := mustTable(t, listing("1.0", stat("/usr/bin/a", "10", "1.0", "1.0", "1")))
	second := mustTable(t, listing("2.0", stat("/usr/bin/a", "11", "2.0", "2.0", "1")))
	ok := &discovery.Document{Objects: []discovery.Object{
		{Kind: discovery.ContentKind, ID: "/etc/x", Status: map[string]any{"packageModified": true}},
	}}
	if err := p.keepPackageFiles(ctx, &packageCheck{mode: store.PackageCheckFull, cur: first}, ok); err != nil {
		t.Fatal(err)
	}
	stored := func() (*packageTable, time.Time) {
		pf, err := h.store.PackageFiles(ctx, "web")
		if err != nil {
			t.Fatal(err)
		}
		tab, err := decodePackageTable(pf.Table)
		if err != nil {
			t.Fatal(err)
		}
		return tab, pf.FullCheckAt
	}
	tab, full := stored()
	if tab.scanned != "1.0" || !tab.flagged["/etc/x"] || !full.Equal(p.start) {
		t.Fatalf("after a full check: scanned %s, flagged %v, full %v", tab.scanned, tab.flagged, full)
	}

	failed := &discovery.Document{Coverage: &discovery.Coverage{KindsFailed: []string{discovery.ContentKind}}}
	stopped := &discovery.Document{Errors: []discovery.Error{{Kind: discovery.ContentKind, Scope: "verify", Message: "stopped"}}}
	for _, doc := range []*discovery.Document{failed, stopped} {
		if err := p.keepPackageFiles(ctx, &packageCheck{mode: store.PackageCheckFast, cur: second, prevFull: full}, doc); err != nil {
			t.Fatal(err)
		}
		if tab, _ := stored(); tab.scanned != "1.0" {
			t.Fatalf("a failed pass replaced the table: scanned %s", tab.scanned)
		}
	}

	p.start = p.start.Add(time.Hour)
	if err := p.keepPackageFiles(ctx, &packageCheck{mode: store.PackageCheckFast, cur: second, prevFull: full}, &discovery.Document{}); err != nil {
		t.Fatal(err)
	}
	tab, full2 := stored()
	if tab.scanned != "2.0" || !full2.Equal(full) || len(tab.flagged) != 0 {
		t.Fatalf("after a fast check: scanned %s, full %v (want %v), flagged %v", tab.scanned, full2, full, tab.flagged)
	}
}

func TestPackageFilesListing(t *testing.T) {
	tab := mustTable(t, []byte("T\t1.5\nA\trhel\nS\tf\t1\t2\t3\t4\t644\t0\t0\t/usr/bin/a\nS\tbroken\nX\trelative\nX\t/usr/x\n"))
	if len(tab.entries) != 2 || tab.adapter != "rhel" {
		t.Errorf("entries = %v", tab.entries)
	}
	if _, err := parsePackageListing([]byte("S\tf\n")); err == nil {
		t.Error("a listing without its header was accepted")
	}
	if bytes.Contains([]byte(tab.entries["/usr/bin/a"]), []byte("\t")) {
		t.Error("tab in a stored entry")
	}
}

func TestPackageCheckNote(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := h.store.PutTarget(ctx, store.Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 10, 29, 12, 0, 0, 0, time.UTC)
	tgt := v1alpha1.Target{Metadata: v1alpha1.ObjectMeta{Name: "web"}}
	note := func() v1alpha1.TargetSummary {
		t.Helper()
		var ts v1alpha1.TargetSummary
		if err := h.eng.packageCheckNote(ctx, &ts, tgt, now, time.Time{}); err != nil {
			t.Fatal(err)
		}
		return ts
	}
	if ts := note(); len(ts.Notes) != 0 || ts.LastFullPackageCheck != nil {
		t.Errorf("no package files table: %+v, want nothing", ts)
	}
	for _, c := range []struct {
		name string
		full time.Time
		want string
	}{
		{"never ran", time.Time{}, "the full package check never ran"},
		{"a day ago", now.Add(-24 * time.Hour), ""},
		{"three days ago", now.Add(-72 * time.Hour), "the full package check last ran 72h0m0s ago, more than twice its interval (24h0m0s)"},
	} {
		if err := h.store.PutPackageFiles(ctx, store.PackageFiles{Target: "web", Table: []byte("x"), FullCheckAt: c.full}); err != nil {
			t.Fatal(err)
		}
		ts := note()
		switch {
		case c.want == "" && len(ts.Notes) > 0:
			t.Errorf("%s: notes %v, want none", c.name, ts.Notes)
		case c.want != "" && (len(ts.Notes) != 1 || !strings.HasPrefix(ts.Notes[0], c.want)):
			t.Errorf("%s: notes %v, want %q", c.name, ts.Notes, c.want)
		case !c.full.IsZero() && (ts.LastFullPackageCheck == nil || !ts.LastFullPackageCheck.Equal(c.full)):
			t.Errorf("%s: last full check %v, want %v", c.name, ts.LastFullPackageCheck, c.full)
		}
	}
}

// TestMassChangeThenFullCheck: a mass change of change times right before
// a pass that runs the full check leaves most entries racy for the next
// pass. They are checked again, but they do not count toward the share
// that turns a pass into a full check, so the next pass stays fast.
func TestMassChangeThenFullCheck(t *testing.T) {
	var prevLines, curLines []string
	for i := range 8000 {
		p := fmt.Sprintf("/usr/share/f%04d", i)
		ctime := "1700000000.0"
		if i < 5711 {
			// Changed half a second before the listing of the full pass.
			ctime = "1700000099.5"
		}
		line := stat(p, "10", "1600000000.0", ctime, fmt.Sprint(i))
		prevLines = append(prevLines, line)
		curLines = append(curLines, line)
	}
	prev := mustTable(t, listing("1700000100.0", prevLines...))
	cur := mustTable(t, listing("1700000110.0", curLines...))
	paths := packageSuspects(prev, cur, nil)
	if len(paths) != 5711 || racyOnly(prev, cur) != 5711 {
		t.Fatalf("suspects %d, racy only %d; want 5711 each", len(paths), racyOnly(prev, cur))
	}
	if fullInstead(prev, cur, len(paths)-racyOnly(prev, cur), true) {
		t.Error("racy entries alone turned the pass into a full check")
	}
	// The same share with real metadata changes does.
	cur.entries["/usr/share/f0000"] += "x"
	if !fullInstead(prev, cur, len(paths), true) {
		t.Error("a quarter of the files changed did not turn the pass into a full check")
	}
}

func TestFullInstead(t *testing.T) {
	var lines []string
	for i := range 8 {
		lines = append(lines, stat("/usr/bin/f"+string(rune('a'+i)), "1", "1.0", "1.0", "1"))
	}
	lines = append(lines, "X\t/usr/share/doc/x", "X\t/usr/share/doc/y", "X\t/usr/share/doc/z")
	cur := mustTable(t, listing("2.0", lines...))
	prev := mustTable(t, listing("1.0"))
	for _, c := range []struct {
		name       string
		prev       *packageTable
		n          int
		mayRunFull bool
		want       bool
	}{
		{"a quarter of the files", prev, 2, true, false},
		{"more than a quarter", prev, 3, true, true},
		{"around a run: stays fast", prev, 8, false, false},
		{"no previous table", nil, 8, true, false},
	} {
		if got := fullInstead(c.prev, cur, c.n, c.mayRunFull); got != c.want {
			t.Errorf("%s: full instead = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestKeepPackageFilesFlagsUnchecked: a package file the pass could not
// read or check is checked again by the next pass.
func TestKeepPackageFilesFlagsUnchecked(t *testing.T) {
	h := newHarness(t)
	ctx := t.Context()
	if err := h.store.PutTarget(ctx, store.Target{Name: "web", Spec: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	p := &pass{e: h.eng, target: target("web", nil), start: time.Now()}
	two := func(scanned string) *packageTable {
		return mustTable(t, listing(scanned, stat("/usr/bin/a", "10", "1.0", "1.0", "1"), stat("/usr/bin/b", "10", "1.0", "1.0", "2")))
	}
	doc := &discovery.Document{Errors: []discovery.Error{{Kind: discovery.ContentKind, Scope: "/usr/bin/a", Message: "permission denied"}}}
	if err := p.keepPackageFiles(ctx, &packageCheck{mode: store.PackageCheckFast, cur: two("100.0")}, doc); err != nil {
		t.Fatal(err)
	}
	pf, err := h.store.PackageFiles(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	tab, err := decodePackageTable(pf.Table)
	if err != nil {
		t.Fatal(err)
	}
	if !tab.flagged["/usr/bin/a"] || tab.flagged["/usr/bin/b"] {
		t.Errorf("flagged = %v, want only the file that was not checked", tab.flagged)
	}
	if got := packageSuspects(tab, two("200.0"), nil); !slices.Equal(got, []string{"/usr/bin/a"}) {
		t.Errorf("next pass checks %v, want the file not checked before", got)
	}
}

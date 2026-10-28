// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// ageStore moves the start of every recorded pass back by d, in the store
// file, as if the passes had run that long ago: a test cannot wait hours
// for a blind window.
func (e *env) ageStore(d time.Duration) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(e.t.Context(), 30*time.Second)
	defer cancel()
	db, err := sql.Open("sqlite", "file:"+e.storePath()+"?_pragma=busy_timeout(10000)")
	if err != nil {
		e.t.Fatalf("open the store file: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, `UPDATE passes SET started_at = started_at - ?`, d.Milliseconds()); err != nil {
		e.t.Fatalf("age the passes: %v", err)
	}
}

// minutesIn returns the number of minutes that follows prefix in out, as
// the commands print a time that is a whole number of minutes: "in 29m".
func minutesIn(out, prefix string) (int, bool) {
	m := regexp.MustCompile(`\b` + regexp.QuoteMeta(prefix) + `(\d+)m\b`).FindStringSubmatch(out)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// TestDetailedExitcode is acceptance item 6 of L1.2: with
// --detailed-exitcode, discover exits 8 after a written generation, 0 when
// nothing changed, and the failure's own code when a pass fails.
func TestDetailedExitcode(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-12")
	lease(t, h.name)
	e := newEnv(t)
	e.initStore()
	e.addHost(h)

	first := e.discover(8, h.name, "--accept-new-host-key", "--detailed-exitcode")
	if first.Generation == nil || *first.Generation != 0 {
		t.Errorf("first discover: generation = %v, want 0", first.Generation)
	}
	// Nothing changed on the host: no generation, exit 0.
	second := e.discover(0, h.name, "--detailed-exitcode")
	if second.Result != "unchanged" || second.Generation != nil {
		t.Errorf("second discover: result = %q, generation = %v; want unchanged, none", second.Result, second.Generation)
	}
	// A failure keeps its own code, flag or not.
	host, port := closedPort(t)
	away := specOf(h)
	away.host, away.port = host, port
	e.writeTarget(away)
	e.discover(3, h.name, "--detailed-exitcode")

	// The code is the same without -o json, and the help names it.
	e.addHost(h)
	if got := e.expect(0, "discover", h.name, "-f", e.targetsDir, "--detailed-exitcode"); got.Stderr != "" {
		t.Errorf("a pass that changed nothing wrote to standard error:\n%s", got.Stderr)
	}
	if help := e.expect(0, "--help"); !strings.Contains(help.Stdout, "8    changed") {
		t.Errorf("lemano --help does not list exit code 8:\n%s", help.Stdout)
	}
}

// TestSchedule is acceptance item 5 of L1.2: the target's interval is
// shown with the next pass, which becomes overdue, and drives blind
// windows.
func TestSchedule(t *testing.T) {
	t.Parallel()
	h := pickHost(t, false, "debian-12")
	lease(t, h.name)
	e := newEnv(t)
	e.initStore()
	e.writeTarget(specWithInterval(h, "30m"))
	began := time.Now()
	e.discover(0, h.name, "--accept-new-host-key")

	sch := e.target(h.name).Status.Schedule
	if sch == nil || sch.Interval != "30m0s" || sch.NextPassDue == nil || sch.Overdue {
		t.Fatalf("schedule after a pass = %+v, want a 30m interval, a due time, not overdue", sch)
	}
	// The next pass is due 30 minutes after the pass began, and the table
	// counts whole minutes: 29 when the check comes within a minute of the
	// pass, and fewer by the minutes the commands in between took.
	table := e.expect(0, "get", "targets").Stdout
	if n, ok := minutesIn(table, "in "); !strings.Contains(table, "NEXT PASS") || !ok || n > 29 || n < 29-int(time.Since(began)/time.Minute) {
		t.Errorf("get targets should show the next pass in 29m (less the %s since the pass began):\n%s", time.Since(began).Round(time.Second), table)
	}
	if hist := e.history(h.name, true); hist.Interval != "30m0s" || len(hist.BlindWindows) != 0 {
		t.Errorf("history: interval = %q, blind windows = %+v; want 30m0s and none", hist.Interval, hist.BlindWindows)
	}

	// Forty-five minutes of silence: the pass is overdue, but one missed
	// pass is not a blind window.
	e.ageStore(45 * time.Minute)
	if sch := e.target(h.name).Status.Schedule; sch == nil || !sch.Overdue {
		t.Errorf("schedule after 45m = %+v, want overdue", sch)
	}
	// Overdue by 15 minutes, and by the minutes the commands took.
	target := e.expect(0, "get", "target", h.name).Stdout
	if n, ok := minutesIn(target, "next pass overdue "); !ok || n < 15 || n > 15+int(time.Since(began)/time.Minute) {
		t.Errorf("get target should say the pass is overdue by 15m (plus the %s since the pass began):\n%s", time.Since(began).Round(time.Second), target)
	}
	if hist := e.history(h.name, true); len(hist.BlindWindows) != 0 {
		t.Errorf("blind windows after one missed interval = %+v, want none", hist.BlindWindows)
	}

	// Another half hour: two intervals without a pass, though none ran.
	e.ageStore(30 * time.Minute)
	hist := e.history(h.name, true)
	if len(hist.BlindWindows) != 1 || hist.BlindWindows[0].To != nil || hist.BlindWindows[0].UnreachablePasses != 0 {
		t.Errorf("blind windows after two missed intervals = %+v, want one open window holding no pass", hist.BlindWindows)
	}
	if table := e.expect(0, "history", h.name, "--passes"); !strings.Contains(table.Stdout, "two intervals of 30m0s") {
		t.Errorf("history --passes should name the interval:\n%s", table.Stdout)
	}

	// A pass ends the window.
	e.discover(0, h.name)
	hist = e.history(h.name, true)
	if len(hist.BlindWindows) != 1 || hist.BlindWindows[0].To == nil {
		t.Errorf("blind windows after the next pass = %+v, want one closed window", hist.BlindWindows)
	}
}

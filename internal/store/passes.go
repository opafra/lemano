// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Pass is the log entry of one discovery pass, written whether or not the
// pass produced a generation. The passes of a target, in time order, are
// what blind windows are computed from.
type Pass struct {
	// ID is the pass ID ("pass-<uuid>"), unique in the store.
	ID string
	// Target is the target's name.
	Target string
	// Run is the run the pass belonged to ("run-<uuid>"), if any.
	Run string
	// StartedAt is when the pass started. It is stored to the millisecond.
	StartedAt time.Time
	// Duration is how long the pass took, stored to the millisecond.
	Duration time.Duration
	// Result is changed, unchanged, unreachable or partial.
	Result PassResult
	// Rebooted is set when the engine saw that the host rebooted since the
	// previous pass.
	Rebooted bool
	// Privilege is what the script ran as: root, or the login user when
	// sudo was not permitted. It is empty for a pass that never ran the
	// script (an unreachable host).
	Privilege PassPrivilege
	// Generation is the generation the pass wrote, if any. It is set by
	// AppendGeneration.
	Generation *int64
	// BootAppID and UptimeSeconds are the volatile facts the pass read,
	// kept here rather than in a generation.
	BootAppID     string
	UptimeSeconds *int64
	// KindsFailed lists the kinds the pass could not read.
	KindsFailed []string
	// Errors lists what went wrong. Messages never hold secrets: they name
	// kinds, paths and failures.
	Errors []PassError
	// OutsideRun is the ID of the run of another tool the pass was taken
	// around, and OutsidePhase whether it was taken before or after that
	// run; both are empty for an ordinary pass.
	OutsideRun   string
	OutsidePhase OutsidePhase
	// OutsideTool, OutsideTitle, OutsideUnit and OutsideBy describe the
	// run, as history shows it: the tool, the run's title, the noun of
	// its units of work, and who ran it. Empty for an ordinary pass.
	OutsideTool, OutsideTitle, OutsideUnit, OutsideBy string
	// OutsideOutcome is how the run ended on the host, given with the
	// pass after it: "ok", "failed" or "unreachable"; empty when not
	// known, and for an ordinary pass.
	OutsideOutcome string
	// PackageCheck is the check of the package files the pass ran:
	// PackageCheckFull or PackageCheckFast; empty when it ran none (no
	// package manager, or the pass stopped before).
	PackageCheck PackageCheck
	// StepTimes is how long each step of the inventory took, by the
	// step's kind ("fact" for the facts), stored to the millisecond; nil
	// when the steps were not timed one by one.
	StepTimes map[string]time.Duration
}

// PackageCheck names the check of the package files a pass ran.
type PackageCheck string

// Package checks.
const (
	// PackageCheckFull: the package manager's own check, which reads
	// every file of every package.
	PackageCheckFull PackageCheck = "full"
	// PackageCheckFast: the metadata of the package files compared with
	// the previous pass's, and only the files that differ checked.
	PackageCheckFast PackageCheck = "fast"
	// PackageCheckOff: the package files could not be listed, and no
	// file said whether it differs from its package.
	PackageCheckOff PackageCheck = "off"
)

// OutsidePhase says when a pass was taken around a run of another tool.
type OutsidePhase string

// Outside phases.
const (
	OutsideBefore OutsidePhase = "before"
	OutsideAfter  OutsidePhase = "after"
)

// PassError is one thing a pass could not read or do.
type PassError struct {
	Kind    string `json:"kind"`
	Scope   string `json:"scope"`
	Message string `json:"message"`
	// Expected marks a privilege gap on a target that runs without root
	// on purpose: skipped because it needs root. Left out when false.
	Expected bool `json:"expected,omitempty"`
	// Reason names why it was not read; Accepted marks a gap that does
	// not make the pass partial (a race, or one the target file
	// accepts). Both are left out when empty.
	Reason   string `json:"reason,omitempty"`
	Accepted bool   `json:"accepted,omitempty"`
}

// PassResult is the outcome of a pass.
type PassResult string

// Pass results.
const (
	PassChanged     PassResult = "changed"
	PassUnchanged   PassResult = "unchanged"
	PassUnreachable PassResult = "unreachable"
	PassPartial     PassResult = "partial"
)

func (r PassResult) valid() bool {
	switch r {
	case PassChanged, PassUnchanged, PassUnreachable, PassPartial:
		return true
	}
	return false
}

// PassPrivilege is what a pass's script ran as.
type PassPrivilege string

// Pass privileges.
const (
	PrivilegeRoot PassPrivilege = "root"
	PrivilegeUser PassPrivilege = "user"
)

func (p PassPrivilege) valid() bool {
	switch p {
	case "", PrivilegeRoot, PrivilegeUser:
		return true
	}
	return false
}

// prepare checks a pass before it is written and normalises its fields.
func (p *Pass) prepare() error {
	switch {
	case p.ID == "":
		return fmt.Errorf("%w: pass ID is empty", ErrInvalid)
	case p.Target == "":
		return fmt.Errorf("%w: pass %s has no target", ErrInvalid, p.ID)
	case p.StartedAt.IsZero():
		return fmt.Errorf("%w: pass %s has no start time", ErrInvalid, p.ID)
	case p.Duration < 0:
		return fmt.Errorf("%w: pass %s has a negative duration", ErrInvalid, p.ID)
	case !p.Result.valid():
		return fmt.Errorf("%w: pass %s has unknown result %q", ErrInvalid, p.ID, p.Result)
	case !p.Privilege.valid():
		return fmt.Errorf("%w: pass %s has unknown privilege %q", ErrInvalid, p.ID, p.Privilege)
	case p.UptimeSeconds != nil && *p.UptimeSeconds < 0:
		return fmt.Errorf("%w: pass %s has a negative uptime", ErrInvalid, p.ID)
	case (p.OutsideRun == "") != (p.OutsidePhase == ""),
		p.OutsidePhase != "" && p.OutsidePhase != OutsideBefore && p.OutsidePhase != OutsideAfter:
		return fmt.Errorf("%w: pass %s needs both an outside run and a known phase, or neither", ErrInvalid, p.ID)
	}
	p.StartedAt = time.UnixMilli(p.StartedAt.UnixMilli()).UTC()
	p.Duration = p.Duration.Truncate(time.Millisecond)
	if p.KindsFailed == nil {
		p.KindsFailed = []string{}
	}
	if p.Errors == nil {
		p.Errors = []PassError{}
	}
	return nil
}

// RecordPass logs a pass that wrote no generation. A pass that wrote one
// is recorded by AppendGeneration, in the same transaction.
func (s *Store) RecordPass(ctx context.Context, p Pass) error {
	if p.Generation != nil {
		return fmt.Errorf("record pass: %w: a pass that wrote a generation is recorded by AppendGeneration", ErrInvalid)
	}
	if err := p.prepare(); err != nil {
		return fmt.Errorf("record pass: %w", err)
	}
	if err := insertPass(ctx, s.writer, p); err != nil {
		return fmt.Errorf("record pass: %w", err)
	}
	return nil
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func insertPass(ctx context.Context, db execer, p Pass) error {
	kinds, err := json.Marshal(p.KindsFailed)
	if err != nil {
		return fmt.Errorf("encode failed kinds of pass %s: %w", p.ID, err)
	}
	errs, err := json.Marshal(p.Errors)
	if err != nil {
		return fmt.Errorf("encode errors of pass %s: %w", p.ID, err)
	}
	var steps any
	if len(p.StepTimes) > 0 {
		ms := make(map[string]int64, len(p.StepTimes))
		for k, d := range p.StepTimes {
			ms[k] = d.Milliseconds()
		}
		b, err := json.Marshal(ms)
		if err != nil {
			return fmt.Errorf("encode step times of pass %s: %w", p.ID, err)
		}
		steps = string(b)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO passes
		(id, target, run, started_at, duration_ms, result, rebooted, privilege, generation,
		 boot_app_id, uptime_seconds, kinds_failed, errors, outside_run, outside_phase,
		 outside_tool, outside_title, outside_unit, outside_by, package_check, step_ms,
		 outside_outcome)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Target, nullString(p.Run), p.StartedAt.UnixMilli(), p.Duration.Milliseconds(),
		string(p.Result), p.Rebooted, nullString(string(p.Privilege)), p.Generation,
		nullString(p.BootAppID), p.UptimeSeconds,
		string(kinds), string(errs), nullString(p.OutsideRun), nullString(string(p.OutsidePhase)),
		nullString(p.OutsideTool), nullString(p.OutsideTitle), nullString(p.OutsideUnit), nullString(p.OutsideBy),
		nullString(string(p.PackageCheck)), steps, nullString(p.OutsideOutcome)); err != nil {
		return fmt.Errorf("insert pass %s: %w", p.ID, err)
	}
	return nil
}

// passColumns lists the columns scanPass reads, in its order.
//
//nolint:gosec // G101: the name is about discovery passes, not passwords
const passColumns = `id, target, run, started_at, duration_ms, result, rebooted, privilege,
	generation, boot_app_id, uptime_seconds, kinds_failed, errors, outside_run, outside_phase,
	outside_tool, outside_title, outside_unit, outside_by, package_check, step_ms,
	outside_outcome`

// Passes returns the passes of target that started at or after since, in
// the order they started. The zero time returns them all.
func (s *Store) Passes(ctx context.Context, target string, since time.Time) ([]Pass, error) {
	var sinceMillis int64 = -1 << 62
	if !since.IsZero() {
		sinceMillis = since.UnixMilli()
	}
	rows, err := s.reader.QueryContext(ctx, "SELECT "+passColumns+
		" FROM passes WHERE target = ? AND started_at >= ? ORDER BY started_at, rowid",
		target, sinceMillis)
	if err != nil {
		return nil, fmt.Errorf("passes of %s: %w", target, err)
	}
	defer func() { _ = rows.Close() }()
	out := []Pass{}
	for rows.Next() {
		p, err := scanPass(rows)
		if err != nil {
			return nil, fmt.Errorf("passes of %s: %w", target, err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("passes of %s: %w", target, err)
	}
	return out, nil
}

// LatestPass returns the most recent pass of target, or an error wrapping
// ErrNotFound if it has none. The engine compares its boot ID with the
// next pass's to see a reboot.
func (s *Store) LatestPass(ctx context.Context, target string) (Pass, error) {
	row := s.reader.QueryRowContext(ctx, "SELECT "+passColumns+
		" FROM passes WHERE target = ? ORDER BY started_at DESC, rowid DESC LIMIT 1", target)
	p, err := scanPass(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Pass{}, fmt.Errorf("latest pass of %s: %w", target, ErrNotFound)
	}
	if err != nil {
		return Pass{}, fmt.Errorf("latest pass of %s: %w", target, err)
	}
	return p, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanPass(sc scanner) (Pass, error) {
	var (
		p        Pass
		run      sql.NullString
		started  int64
		duration int64
		result   string
		priv     sql.NullString
		gen      sql.NullInt64
		boot     sql.NullString
		uptime   sql.NullInt64
		kinds    string
		errs     string
		oRun     sql.NullString
		oPhase   sql.NullString
		oTool    sql.NullString
		oTitle   sql.NullString
		oUnit    sql.NullString
		oBy      sql.NullString
		pkgCheck sql.NullString
		stepMs   sql.NullString
		oOutcome sql.NullString
	)
	if err := sc.Scan(&p.ID, &p.Target, &run, &started, &duration, &result, &p.Rebooted,
		&priv, &gen, &boot, &uptime, &kinds, &errs, &oRun, &oPhase, &oTool, &oTitle, &oUnit, &oBy, &pkgCheck, &stepMs, &oOutcome); err != nil {
		return Pass{}, err
	}
	if stepMs.Valid {
		var ms map[string]int64
		if err := json.Unmarshal([]byte(stepMs.String), &ms); err != nil {
			return Pass{}, fmt.Errorf("step times of pass %s: %w", p.ID, ErrCorrupt)
		}
		p.StepTimes = make(map[string]time.Duration, len(ms))
		for k, v := range ms {
			p.StepTimes[k] = time.Duration(v) * time.Millisecond
		}
	}
	p.PackageCheck = PackageCheck(pkgCheck.String)
	p.OutsideOutcome = oOutcome.String
	p.Run = run.String
	p.OutsideRun, p.OutsidePhase = oRun.String, OutsidePhase(oPhase.String)
	p.OutsideTool, p.OutsideTitle, p.OutsideUnit, p.OutsideBy = oTool.String, oTitle.String, oUnit.String, oBy.String
	p.StartedAt = time.UnixMilli(started).UTC()
	p.Duration = time.Duration(duration) * time.Millisecond
	p.Result = PassResult(result)
	p.Privilege = PassPrivilege(priv.String)
	if gen.Valid {
		p.Generation = &gen.Int64
	}
	p.BootAppID = boot.String
	if uptime.Valid {
		p.UptimeSeconds = &uptime.Int64
	}
	if err := json.Unmarshal([]byte(kinds), &p.KindsFailed); err != nil {
		return Pass{}, fmt.Errorf("pass %s: failed kinds: %w: %w", p.ID, ErrCorrupt, err)
	}
	if err := json.Unmarshal([]byte(errs), &p.Errors); err != nil {
		return Pass{}, fmt.Errorf("pass %s: errors: %w: %w", p.ID, ErrCorrupt, err)
	}
	return p, nil
}

// nullString stores an empty string as NULL.
func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

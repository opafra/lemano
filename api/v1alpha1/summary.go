// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import "time"

// SummaryFormatVersion is the version of the [Summary] shape. Its minor
// number grows when fields are added; its major number when a field is
// removed or changes meaning, so a reader checks the major number.
const SummaryFormatVersion = "1.0"

// DefaultSummaryPeriod is the period a summary covers unless told
// otherwise: a day, matching a daily timer.
const DefaultSummaryPeriod = 24 * time.Hour

// SinceBaseline is the Since value of a summary of each target's changes
// since its baseline.
const SinceBaseline = "baseline"

// SummaryRequest asks what changed on targets in a period, from what the
// store recorded. It reads the store only and connects to no server.
//
// With Names, those targets are summarised; with Selector, the targets
// whose labels match; with neither, every target in the store.
type SummaryRequest struct {
	Names    []string `json:"names,omitempty"`
	Selector string   `json:"selector,omitempty"`
	// Since is the period: a Go duration ending now ("24h", "168h"), or
	// SinceBaseline for each target's changes since its baseline. Empty
	// means DefaultSummaryPeriod.
	Since string `json:"since,omitempty"`
}

// The states of a target in a summary, from the one that most needs
// someone to the one that needs nobody.
const (
	// SummaryAttention: the target has an open condition, which a
	// command answers.
	SummaryAttention = "attention"
	// SummaryNotRead: the target was not seen as expected: its pass is
	// overdue, a blind window is open, or its latest pass was
	// unreachable, partial or failed to read a kind.
	SummaryNotRead = "notRead"
	// SummaryNoBaseline: the summary is since each target's baseline and
	// this one has none.
	SummaryNoBaseline = "noBaseline"
	// SummaryChanged: generations were written in the period; in a
	// summary since the baseline, the latest generation differs from it.
	SummaryChanged = "changed"
	// SummaryUnchanged: none of the above.
	SummaryUnchanged = "unchanged"
)

// Summary is what changed on targets in a period, who did it, and what
// needs attention.
type Summary struct {
	// FormatVersion is SummaryFormatVersion.
	FormatVersion string `json:"formatVersion"`
	// Since and Until bound the period: a generation belongs to it when
	// it was written after Since and up to Until. Since is absent for a
	// summary since each target's baseline (Baseline set).
	Since    *time.Time `json:"since,omitempty"`
	Until    time.Time  `json:"until"`
	Baseline bool       `json:"baseline,omitempty"`
	// Headline says the whole summary in one line, as the text output
	// starts.
	Headline string `json:"headline"`
	// Counts counts the targets by state.
	Counts SummaryCounts `json:"counts"`
	// Targets are in the order of their names.
	Targets []TargetSummary `json:"targets"`
}

// FirstPackageCheck is what a target's first full package check found.
type FirstPackageCheck struct {
	// Differ are the package files that differ from their package's copy.
	Differ []string `json:"differ"`
	// Missing are the files a package installed that are gone.
	Missing []string `json:"missing"`
}

// SummaryCounts counts a summary's targets by state.
type SummaryCounts struct {
	Targets    int `json:"targets"`
	Attention  int `json:"attention"`
	NotRead    int `json:"notRead"`
	NoBaseline int `json:"noBaseline,omitempty"`
	Changed    int `json:"changed"`
	Unchanged  int `json:"unchanged"`
}

// TargetSummary is one target in a summary.
type TargetSummary struct {
	Name string `json:"name"`
	// State is one of the summary states: the first that applies, in
	// the order attention, notRead, noBaseline, changed, unchanged.
	State string `json:"state"`
	// Conditions are the target's open conditions.
	Conditions []Condition `json:"conditions,omitempty"`
	// NotRead says why the target was not seen as expected; empty when it
	// was.
	NotRead []SummaryNotReadReason `json:"notRead,omitempty"`
	// Baseline is the generation compared from in a summary since the
	// baseline; nil otherwise, or when the target has none.
	Baseline *int64 `json:"baseline,omitempty"`
	// From and To are the generations the changes are counted between:
	// the latest generation written before the period (or the baseline)
	// and the latest one. When the target's first generation was written
	// in the period, FirstDiscovery is set and From is 0. Both are
	// absent when the target has no generation.
	From           *int64 `json:"from,omitempty"`
	To             *int64 `json:"to,omitempty"`
	FirstDiscovery bool   `json:"firstDiscovery,omitempty"`
	// Generations are the generations written in the period, oldest
	// first.
	Generations []SummaryGeneration `json:"generations,omitempty"`
	// Runs are the runs of other tools in the period whose pass after
	// wrote no generation: a run that changed nothing (result unchanged),
	// or one the pass after could not read. They have no seq.
	Runs []RunPass `json:"runs,omitempty"`
	// Facts are the facts that differ between From and To, by their
	// dotted name; their values are left out.
	Facts []string `json:"facts,omitempty"`
	// Groups are the objects added, removed or changed between From and
	// To, grouped by kind, change and attribution, the largest first.
	Groups []ChangeGroup `json:"groups,omitempty"`
	// Kinds are the kinds whose coverage state differs between From and
	// To; their objects are not in Groups.
	Kinds []KindChange `json:"kinds,omitempty"`
	// ObjectsChanged counts the objects in Groups.
	ObjectsChanged int `json:"objectsChanged"`
	// ObjectsChangedSinceBaseline counts the objects of the latest
	// generation that are not in sync with the baseline (changed, added
	// or missing); nil when the target has no baseline.
	ObjectsChangedSinceBaseline *int `json:"objectsChangedSinceBaseline,omitempty"`
	// LastCompletePass is when the latest pass that read the whole target
	// (changed or unchanged) started; nil when none did.
	LastCompletePass *time.Time `json:"lastCompletePass,omitempty"`
	// Overdue is set when the next pass is due and has not happened.
	Overdue bool `json:"overdue,omitempty"`
	// GapsNotRead counts what the latest pass did not read, by reason and
	// whether the target accepts it; expected privilege gaps are not
	// listed.
	GapsNotRead []NotReadGap `json:"gapsNotRead,omitempty"`
	// KindsNotRead counts the kinds the latest generation did not read:
	// failed, skipped because they need root, or not supported.
	KindsNotRead int `json:"kindsNotRead"`
	// LastFullPackageCheck is when the package manager's full check last
	// ran whole on the target; nil when it never did, or when the target
	// has no package manager Lemano knows.
	LastFullPackageCheck *time.Time `json:"lastFullPackageCheck,omitempty"`
	// FirstPackageCheck is what the target's first full package check
	// found, when it ran in the period: the starting point, not changes.
	// Those files are not in Groups and never make the target need
	// attention.
	FirstPackageCheck *FirstPackageCheck `json:"firstPackageCheck,omitempty"`
	// Notes say what is worth knowing but needs no action now, such as a
	// full package check older than twice its interval. They do not
	// change State.
	Notes []string `json:"notes,omitempty"`
	// Actions are the commands that act on what the summary shows: the
	// diff of the period, the command a condition asks for.
	Actions []string `json:"actions,omitempty"`
}

// The reasons a target was not seen as expected.
const (
	// NotReadOverdue: the next pass was due at Since and has not run.
	NotReadOverdue = "overdue"
	// NotReadBlindWindow: no pass succeeded for two intervals; the window
	// opened at Since and is still open.
	NotReadBlindWindow = "blindWindow"
	// NotReadUnreachable: the latest Passes passes, since Since, found the
	// target unreachable.
	NotReadUnreachable = "unreachable"
	// NotReadPartial: the latest pass, at Since, could not read
	// everything.
	NotReadPartial = "partial"
	// NotReadKindsFailed: the latest generation could not read the
	// kinds named in Kinds.
	NotReadKindsFailed = "kindsFailed"
)

// SummaryNotReadReason is one reason a target was not seen as expected.
type SummaryNotReadReason struct {
	// Reason is one of the NotRead values.
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
	// Passes counts the unreachable passes, for NotReadUnreachable.
	Passes int `json:"passes,omitempty"`
	// Kinds names the kinds that failed, for NotReadKindsFailed.
	Kinds []string `json:"kinds,omitempty"`
}

// NotReadGap counts what the latest pass did not read for one reason.
// Gaps the target accepts (Accepted) do not make the pass partial; the
// pass still names them.
type NotReadGap struct {
	Reason   string `json:"reason"`
	Count    int    `json:"count"`
	Accepted bool   `json:"accepted,omitempty"`
}

// SummaryGeneration is one generation written in a summary's period.
type SummaryGeneration struct {
	Seq       int64     `json:"seq"`
	Trigger   string    `json:"trigger"`
	CreatedAt time.Time `json:"createdAt"`
	// Summary says what it records in a few words, as history does.
	Summary string `json:"summary"`
	// Source, Trial and Approval are a revert's or a trial's, as history
	// gives them.
	Source   *int64    `json:"source,omitempty"`
	Trial    *TrialRef `json:"trial,omitempty"`
	Approval string    `json:"approval,omitempty"`
	// Run is the outside run a generation of trigger run records.
	Run *RunRef `json:"run,omitempty"`
}

// The changes of a [ChangeGroup].
const (
	ChangeAdded   = "added"
	ChangeRemoved = "removed"
	ChangeChanged = "changed"
)

// ConfidenceLemano is the confidence of a change Lemano itself made: a
// revert or a trial wrote it.
const ConfidenceLemano Confidence = "lemano"

// ChangeGroup is a set of objects of one kind that changed the same way
// for the same cause: forty packages upgraded by one unattended upgrade
// are one group.
type ChangeGroup struct {
	Kind string `json:"kind"`
	// Change is added, removed or changed: what happened to the objects
	// between From and To.
	Change string `json:"change"`
	Count  int    `json:"count"`
	// Attribution is the cause the group's objects share.
	Attribution GroupAttribution `json:"attribution"`
	// Objects are the first identities ("Kind/identity"), sorted; More
	// counts the others.
	Objects []string `json:"objects"`
	More    int      `json:"more,omitempty"`
}

// GroupAttribution is what is known about the cause of a group's changes:
// the latest record that attributes each of them. It never holds a
// command line.
type GroupAttribution struct {
	// Confidence is package, evidence, unknown, or lemano for a change a
	// revert or a trial made.
	Confidence Confidence `json:"confidence"`
	// Source is the log the record comes from (apt, dpkg, dnf, dnf-rpm,
	// sudo, auditd), or revert or trial.
	Source string `json:"source,omitempty"`
	// User is who did it, when the log says.
	User string `json:"user,omitempty"`
	// Program is the program that ran, without its arguments: apt's
	// command, sudo's command, the executable of an audited call.
	Program string `json:"program,omitempty"`
	// Action is what a package operation did: install, upgrade, remove.
	Action string `json:"action,omitempty"`
	// Generation is the revert's or the trial's generation, or the one
	// read after an outside run.
	Generation *int64 `json:"generation,omitempty"`
	// Run and Note name, for confidence run, the outside run (its title,
	// else its ID) and what in the run changed the objects, when the
	// run said.
	Run  string `json:"run,omitempty"`
	Note string `json:"note,omitempty"`
}

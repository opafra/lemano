// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import (
	"strings"
	"time"
)

// Trial windows: how long the host waits, after a revert, before it
// undoes the change by itself unless it is confirmed.
const (
	DefaultTrialWindow = 5 * time.Minute
	MinTrialWindow     = time.Minute
	MaxTrialWindow     = 60 * time.Minute
)

// The trial modes of a revert.
const (
	// TrialAuto runs a trial when the revert writes a file that controls
	// access to the host (sshd's configuration, sudoers, PAM, firewall
	// rules, authorized keys), and none otherwise. It is the default.
	TrialAuto = ""
	// TrialOn always runs a trial.
	TrialOn = "on"
	// TrialOff never runs one.
	TrialOff = "off"
)

// RevertRequest puts the files and kernel parameters of a target back to
// how generation To recorded them.
//
// With neither Paths nor SysctlKeys, every File and Sysctl object that
// differs between generation To and the live host is reverted; with
// either, only those named.
type RevertRequest struct {
	// Filename is a target file or a directory of them, read recursively.
	// Empty means the current directory.
	Filename string `json:"filename,omitempty"`
	// Name is the target.
	Name string `json:"name"`
	// To is the generation to go back to.
	To int64 `json:"to"`
	// Paths are the files to revert, as absolute paths.
	Paths []string `json:"paths,omitempty"`
	// SysctlKeys are the kernel parameters to revert: the live value, and
	// the files that set the value at boot.
	SysctlKeys []string `json:"sysctlKeys,omitempty"`
	// DeleteAdded deletes the files that generation To did not have.
	// Without it they are listed and kept.
	DeleteAdded bool `json:"deleteAdded,omitempty"`
	// DryRun shows the plan and writes nothing.
	DryRun bool `json:"dryRun,omitempty"`
	// Trial is TrialAuto, TrialOn or TrialOff.
	Trial string `json:"trial,omitempty"`
	// TrialWindow is the trial's window, a Go duration ("5m"); empty
	// means DefaultTrialWindow.
	TrialWindow string `json:"trialWindow,omitempty"`
	// Reloads are the services to reload after a successful write, by
	// name ("sshd", "nginx"). A name is resolved to the unit the host has:
	// sshd is ssh.service on the Debian family.
	Reloads []string `json:"reloads,omitempty"`
	// Content says which content changes the plan spells out: ContentNone,
	// ContentSafe or ContentAll, with the rules of a diff.
	Content ContentMode `json:"content,omitempty"`
	// ExpectPlan is the PlanDigest of a plan someone approved. Giving it is
	// the approval: the revert reads the host, builds its plan, and writes
	// only if the plan has this digest. Otherwise nothing is written and
	// the error has the reason ConfirmationRequired.
	ExpectPlan string `json:"expectPlan,omitempty"`
}

// ValidPlanDigest reports whether s has the form of a plan digest:
// "hmac-sha256:" and 64 lowercase hexadecimal digits.
func ValidPlanDigest(s string) bool {
	hexDigits, ok := strings.CutPrefix(s, "hmac-sha256:")
	if !ok || len(hexDigits) != 64 {
		return false
	}
	for _, c := range hexDigits {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// The reasons a change of a revert is skipped before anything is written.
const (
	// SkipNotStored: generation To does not hold the file's content
	// (larger than the content limit, excluded, or not read).
	SkipNotStored = "notStored"
	// SkipAdded: the file was added after generation To; it is deleted
	// only with DeleteAdded.
	SkipAdded = "added"
	// SkipNotRead: the pass the plan was made from could not read the
	// file, so its live state is not known.
	SkipNotRead = "notRead"
	// SkipNotRegular: a directory or a symbolic link, in one of the two
	// states; only regular files are reverted in this version.
	SkipNotRegular = "notRegular"
	// SkipExcluded: the target's excludePaths name the file.
	SkipExcluded = "excluded"
	// SkipNeedsRoot: the target runs with privilege user and the change
	// needs root: a file the login does not own, or a kernel parameter.
	SkipNeedsRoot = "needsRoot"
	// SkipNoValue: generation To or the live host has no value for the
	// kernel parameter, or a value that cannot be set (several lines).
	SkipNoValue = "noValue"
)

// SkipText says in words why a change is skipped.
func SkipText(reason string) string {
	switch reason {
	case SkipNotStored:
		return "its content is not stored in that generation (oversize, excluded or not read)"
	case SkipAdded:
		return "added since that generation; kept (delete it with --delete-added)"
	case SkipNotRead:
		return "the fresh pass could not read it, so its live state is not known"
	case SkipNotRegular:
		return "a directory or a symbolic link: not reverted in this version"
	case SkipExcluded:
		return "excluded by the target"
	case SkipNeedsRoot:
		return "needs root, and the target runs with privilege: user"
	case SkipNoValue:
		return "no value that can be set, in that generation or on the host"
	}
	return reason
}

// The operations of a change, as generations record them.
const (
	OpCreate = "create"
	OpUpdate = "update"
	OpDelete = "delete"
	OpReload = "reaction:reload"
)

// The results of a change.
const (
	ResultApplied = "applied"
	ResultSkipped = "skipped"
	ResultFailed  = "failed"
	// ResultUnknown: the host did not answer for the change, for example
	// because the connection was cut.
	ResultUnknown = "unknown"
)

// ValueChange is a value before and after a change: From is the live
// value, To the one the revert sets. An empty side has no value.
type ValueChange struct {
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// RevertChange is one change of a revert: its plan and, once written, its
// result.
type RevertChange struct {
	// ID is the object: "File//etc/hosts", "Sysctl/vm.swappiness",
	// "Service/ssh" for a reload.
	ID string `json:"id"`
	// Op is OpCreate, OpUpdate, OpDelete or OpReload.
	Op string `json:"op"`
	// Skip is one of the Skip reasons when the change is not attempted.
	Skip string `json:"skip,omitempty"`
	// Fields lists the owner, group and mode of a file that the revert
	// changes, from the live value to generation To's.
	Fields []FieldChange `json:"fields,omitempty"`
	// ContentChanged says the file's content differs from generation
	// To's; Content holds the lines that change, or why they are not
	// shown, when the request asked for content.
	ContentChanged bool           `json:"contentChanged,omitempty"`
	Content        *ContentChange `json:"content,omitempty"`
	// Live and Persisted are a kernel parameter's live value and the
	// value set at boot; Sources are the files that set it, which the
	// revert puts back as File changes of their own.
	Live      *ValueChange `json:"live,omitempty"`
	Persisted *ValueChange `json:"persisted,omitempty"`
	Sources   []string     `json:"sources,omitempty"`
	// SourcesNotKept are files that set the parameter at boot and that
	// Lemano does not keep (outside the places File reads): they are not
	// reverted, so the value set at boot may stay as it is.
	SourcesNotKept []string `json:"sourcesNotKept,omitempty"`
	// SetsSysctl lists the kernel parameters a file sets at boot.
	SetsSysctl []string `json:"setsSysctl,omitempty"`
	// UsedBy lists the services that probably read the file, as
	// information: nothing is reloaded unless asked.
	UsedBy []string `json:"usedBy,omitempty"`
	// Validator is the check the host runs on the new file before it
	// replaces the live one: "sshd" or "sudoers".
	Validator string `json:"validator,omitempty"`
	// Note says something to know about the change, in a fixed text: the
	// SSH server is restarted because a file that decides where it
	// listens is reverted.
	Note string `json:"note,omitempty"`
	// Access marks a file that controls access to the host.
	Access bool `json:"access,omitempty"`
	// Result is ResultApplied, ResultSkipped, ResultFailed or
	// ResultUnknown once the revert ran; Reason says why it was not
	// applied. A file changed on the host since the plan was made is
	// skipped with the reason ReasonChangedSincePreview.
	Result string `json:"result,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ReasonChangedSincePreview is the reason of a file the host refused to
// write because its content changed after the plan was made.
const ReasonChangedSincePreview = "changed since the preview"

// KindNotReverted counts the objects of a kind that differ between the
// live host and generation To and that this version does not revert.
type KindNotReverted struct {
	Kind    string `json:"kind"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Changed int    `json:"changed"`
}

// TrialPlan is the trial a revert runs.
type TrialPlan struct {
	// Window is how long the host waits before undoing, as a Go duration.
	Window string `json:"window"`
	// Asked is true when the request asked for it; otherwise it runs
	// because the revert writes a file that controls access.
	Asked bool `json:"asked,omitempty"`
}

// RevertPlan is what a revert would change, from the live state that a
// fresh pass read under the target's lock.
type RevertPlan struct {
	Target string `json:"target"`
	// To is the generation the revert goes back to; Live the generation
	// that records the live state.
	To   int64 `json:"to"`
	Live int64 `json:"live"`
	// Privilege is what the writes run as: root or user.
	Privilege string `json:"privilege"`
	// Filtered is set when the request named paths or kernel parameters:
	// only those were considered, and nothing else was looked at.
	Filtered bool `json:"filtered,omitempty"`
	// Changes are the files, then the kernel parameters, then the
	// reloads.
	Changes []RevertChange `json:"changes"`
	// NotReverted lists the other kinds that differ.
	NotReverted []KindNotReverted `json:"notReverted,omitempty"`
	// KindsNotRead lists the kinds a revert writes that the fresh pass
	// could not read (Sysctl without the sysctl tool): they are left out
	// of the plan.
	KindsNotRead []string `json:"kindsNotRead,omitempty"`
	// Trial is set when the revert runs as a trial.
	Trial *TrialPlan `json:"trial,omitempty"`
	// PlanDigest identifies what this revert would do on the host: the
	// target, the generation, the options that change the writes, and for
	// each change its kind, path or key, action, and the keyed hashes of
	// the content before and after, with mode and owner. It holds nothing
	// that moves when something else changes on the host (times, pass
	// IDs, the live generation number, objects the revert does not touch).
	// "hmac-sha256:" followed by 64 hexadecimal digits, keyed with the
	// store's hash key, so it says nothing about the content of a file.
	// Pass it back as ExpectPlan to approve exactly this plan.
	PlanDigest string `json:"planDigest,omitempty"`
}

// Pending counts the changes the revert would attempt.
func (p *RevertPlan) Pending() int {
	n := 0
	for _, c := range p.Changes {
		if c.Attempted() {
			n++
		}
	}
	return n
}

// Attempted reports whether the revert sends the change to the host. A
// kernel parameter whose live value is already generation To's is not
// sent: only the files that set it at boot are.
func (c RevertChange) Attempted() bool {
	if c.Skip != "" {
		return false
	}
	if strings.HasPrefix(c.ID, "Sysctl/") {
		return c.Live != nil
	}
	return true
}

// TrialStatus is a trial that was started on the host.
type TrialStatus struct {
	ID string `json:"id"`
	// Window is its window, as a Go duration.
	Window string `json:"window"`
	// ExpiresAt is when the host undoes the change unless confirmed.
	ExpiresAt time.Time `json:"expiresAt"`
	// Generation is the generation that records the trial.
	Generation int64 `json:"generation"`
	// LoginError is set when the fresh login after the write failed: the
	// change is then undone at once through the write's session, or, if
	// that fails too, by the host's timer.
	LoginError *Error `json:"loginError,omitempty"`
	// Outcome is the trial's outcome as far as this command knows it:
	// pending (the host's timer will undo it), confirmed, or undone.
	Outcome string `json:"outcome"`
	// Approval says how it was confirmed: ApprovalTyped or
	// ApprovalAutoConfirm.
	Approval string `json:"approval,omitempty"`
	// ConfirmError is set when the confirmation could not reach the host.
	ConfirmError *Error `json:"confirmError,omitempty"`
	// UndoError is set when the trial could not be undone at once: the
	// host's timer undoes it when the window ends, unless NoTimer.
	UndoError *Error `json:"undoError,omitempty"`
	// UndoneByHost is set when the host itself found, right after
	// restarting its SSH server, that it did not listen where the target
	// connects, and undid the trial at once.
	UndoneByHost bool `json:"undoneByHost,omitempty"`
	// NoTimer is set when the host's timer was stopped and the undo then
	// failed: nothing will undo the change on its own.
	NoTimer bool `json:"noTimer,omitempty"`
}

// The outcomes of a trial.
const (
	TrialPending        = "pending"
	TrialConfirmed      = "confirmed"
	TrialReverted       = "reverted"
	TrialPartlyReverted = "partlyReverted"
	TrialNotReverted    = "notReverted"
	// TrialUndone: not kept, and undone at once by Lemano.
	TrialUndone = "undone"
)

// How a revert was approved, or a trial kept. A prompter answers one of
// them, or "" for no.
const (
	// ApprovalTyped: someone typed yes at the terminal.
	ApprovalTyped = "typed"
	// ApprovalAutoApprove: the command was run with --auto-approve.
	ApprovalAutoApprove = "auto-approve"
	// ApprovalAutoConfirm: the trial was kept with --auto-confirm, once
	// the fresh login worked.
	ApprovalAutoConfirm = "auto-confirm"
	// ApprovalExpectPlan: the command was given the digest of a plan that
	// was shown (--expect-plan), and the plan it built had that digest.
	ApprovalExpectPlan = "expect-plan"
)

// ApprovalText says an approval in words.
func ApprovalText(a string) string {
	switch a {
	case ApprovalTyped:
		return "yes typed at a terminal"
	case ApprovalAutoApprove:
		return "--auto-approve"
	case ApprovalAutoConfirm:
		return "--auto-confirm"
	case ApprovalExpectPlan:
		return "--expect-plan (the plan shown earlier, unchanged)"
	}
	return a
}

// RevertResponse is the outcome of a revert.
type RevertResponse struct {
	// Before is the fresh pass the plan was made from.
	Before DiscoverResult `json:"before"`
	// Plan is what the revert changes; the changes carry their results
	// once written.
	Plan *RevertPlan `json:"plan,omitempty"`
	// Cancelled is true when the plan was not approved: nothing was
	// written.
	Cancelled bool `json:"cancelled,omitempty"`
	// Written is true once the write step ran on the host.
	Written bool `json:"written"`
	// Generation is the generation that records the revert.
	Generation *int64 `json:"generation,omitempty"`
	// Status is the recorded generation's status: complete, partial or
	// failed.
	Status string `json:"status,omitempty"`
	// Approval says how the plan was approved: ApprovalTyped,
	// ApprovalAutoApprove or ApprovalExpectPlan.
	Approval string `json:"approval,omitempty"`
	// Trial is set when the revert ran as a trial.
	Trial *TrialStatus `json:"trial,omitempty"`
	// After is the pass run once the revert is recorded, which records
	// the observed state; nil when it did not run.
	After *DiscoverResult `json:"after,omitempty"`
}

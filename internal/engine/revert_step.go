// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

// The operations of the write step, as its records name them.
const (
	stepTrial   = 'T'
	stepWrite   = 'W'
	stepDelete  = 'D'
	stepSysctl  = 'S'
	stepReload  = 'R'
	stepConfirm = 'C'
)

const (
	// expectAbsent is the expected state of a file to create.
	expectAbsent = "absent"
	// reasonStale is the reason the write step gives for a file whose
	// content changed after the plan was made.
	reasonStale = "changed since the preview"

	validatorSSHD    = "sshd"
	validatorSudoers = "sudoers"
)

// WriteStep runs a revert's write step on a session: the one script that
// changes a host. The host side implements it; the engine gives it the
// changes and reads one answer per change.
type WriteStep interface {
	// Run sends the request over the session, under sudo as the mode
	// says, and returns the answers: the trial's first when there is one,
	// then one per change in the order given. An error means the answers
	// are not known; what the host did is then unknown.
	Run(ctx context.Context, sess connector.Session, req WriteRequest, sudo connector.SudoMode) ([]WriteAnswer, error)
	// Confirm keeps a trial's changes: the host stops the timer and
	// removes the trial's folder.
	Confirm(ctx context.Context, sess connector.Session, trialID string, sudo connector.SudoMode) (WriteAnswer, error)
	// Undo undoes a trial at once: the host stops the timer and runs the
	// trial's undo script.
	Undo(ctx context.Context, sess connector.Session, trialID string, sudo connector.SudoMode) (WriteAnswer, error)
	// NewTrialID returns an ID for a new trial.
	NewTrialID() (string, error)
}

// WriteRequest is what one write step does.
type WriteRequest struct {
	// Trial, when set, is armed before anything is written.
	Trial *WriteTrial
	// Changes are written in this order.
	Changes []WriteChange
	// Helpers is the helper library.
	Helpers string
	// Timeout bounds the step on the host: the target's pass timeout,
	// since one step writes many files.
	Timeout time.Duration
}

// WriteTrial is a trial to arm: the host undoes the changes after Window
// unless it is confirmed.
type WriteTrial struct {
	ID     string
	Window time.Duration
}

// WriteChange is one change of a write step. Op is stepWrite, stepDelete,
// stepSysctl or stepReload; Subject is the path, the sysctl key or the
// unit.
type WriteChange struct {
	Op      byte
	Subject string
	// For a write: the content, the mode (four octal digits), the owner
	// and group, and the check to run on the new file ("", "sshd" or
	// "sudoers").
	Content            []byte
	Mode, Owner, Group string
	Validator          string
	// Expect is, for a write or a delete, the SHA-256 the live file must
	// still have (lowercase hexadecimal), or expectAbsent for a file to
	// create.
	Expect string
	// Value is a sysctl key's value.
	Value string
	// Port and Address, for a reload of the SSH server, are where the
	// target connects: the host checks it listens there after the restart.
	Port    int
	Address string
}

// WriteAnswer is the host's answer for one change: its operation and
// subject, applied, skipped or failed, the reason, and for a file written
// the SHA-256 of its new content. A reason is a fixed text, never a file's
// content.
type WriteAnswer struct {
	Op      byte
	Subject string
	Status  string
	SHA256  string
	Reason  string
	// UndoIn is, for the answer to a trial the host times with at, how long
	// after the answer the host runs the undo. Zero: not said.
	UndoIn time.Duration
}

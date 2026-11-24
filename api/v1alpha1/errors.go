// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import (
	"errors"
	"time"
)

// Reason classifies an [Error]. Callers
// test the reason, never the message.
type Reason string

// Reasons.
const (
	// ReasonInvalid: the request is malformed, for example a bad selector
	// or two options that cannot be combined.
	ReasonInvalid Reason = "Invalid"
	// ReasonInvalidTargets: target files could not be loaded.
	ReasonInvalidTargets Reason = "InvalidTargets"
	// ReasonNotFound: a target, generation or store does not exist.
	ReasonNotFound Reason = "NotFound"
	// ReasonAlreadyExists: init found a store already in place.
	ReasonAlreadyExists Reason = "AlreadyExists"
	// ReasonKey: the store's key or passphrase is missing, unreadable or
	// wrong.
	ReasonKey Reason = "Key"
	// ReasonUnreachable: no session could be opened to a target (network,
	// authentication, credential or connect timeout).
	ReasonUnreachable Reason = "Unreachable"
	// ReasonHostKeyUnknown: the target's host key is not pinned.
	ReasonHostKeyUnknown Reason = "HostKeyUnknown"
	// ReasonHostKeyChanged: the target presented a host key other than
	// the pinned one.
	ReasonHostKeyChanged Reason = "HostKeyChanged"
	// ReasonHostKeyUnexpected: the target's host key, or the key pinned
	// for it, is not one its hostKey setting names. HostKey is the key it
	// presented, when it got that far, and PinnedKeys the pinned keys the
	// setting does not name.
	ReasonHostKeyUnexpected Reason = "HostKeyUnexpected"
	// ReasonFingerprintMismatch: rekey found no host key with the given
	// fingerprint.
	ReasonFingerprintMismatch Reason = "FingerprintMismatch"
	// ReasonIdentityChanged: the target's machine identity changed.
	ReasonIdentityChanged Reason = "IdentityChanged"
	// ReasonLockHeld: another command holds the target's lock.
	ReasonLockHeld Reason = "LockHeld"
	// ReasonNotLocked: unlock found no lock on the target.
	ReasonNotLocked Reason = "NotLocked"
	// ReasonIntegrity: stored history does not verify or is corrupt.
	ReasonIntegrity Reason = "Integrity"
	// ReasonCanceled: the request was interrupted.
	ReasonCanceled Reason = "Canceled"
	// ReasonTrialPending: a revert was refused because a trial on the
	// target is not confirmed and its window is still open; Details holds
	// the generation and when the host undoes it.
	ReasonTrialPending Reason = "TrialPending"
	// ReasonUnfinishedTrial: a revert, or an end-trial that names no
	// trial, was refused because trials are left on the host with nothing
	// to finish them; Details lists their IDs.
	ReasonUnfinishedTrial Reason = "UnfinishedTrial"
	// ReasonNoUnfinishedTrial: end-trial was refused because the target
	// has no unfinished trial.
	ReasonNoUnfinishedTrial Reason = "NoUnfinishedTrial"
	// ReasonConfirmationRequired: the command would write on a server,
	// there is nobody to approve it, and it showed what it would do
	// without writing anything.
	ReasonConfirmationRequired Reason = "ConfirmationRequired"
	// ReasonPartial: the command completed but did not do everything it
	// was asked, such as a revert in which a change was not applied.
	ReasonPartial Reason = "Partial"
	// ReasonInternal: anything else.
	ReasonInternal Reason = "Internal"
)

// Error is an error returned across the API boundary.
type Error struct {
	// Reason classifies the error.
	Reason Reason `json:"reason"`
	// Message explains it for people. It never holds secrets.
	Message string `json:"message"`
	// Target is the target concerned, if any.
	Target string `json:"target,omitempty"`
	// Holder is the lock holder, for ReasonLockHeld.
	Holder *LockHolder `json:"holder,omitempty"`
	// HostKey is the key the target presented, for the host key reasons.
	HostKey *HostKey `json:"hostKey,omitempty"`
	// PinnedKeys are the keys pinned for the target, for
	// ReasonHostKeyChanged.
	PinnedKeys []HostKey `json:"pinnedKeys,omitempty"`
	// JumpHost is the jump host, as host:port, when the error happened
	// there rather than at the target: HostKey and PinnedKeys are then
	// that hop's.
	JumpHost string `json:"jumpHost,omitempty"`
	// Details are the facts behind some reasons, as data: a script reads
	// them instead of the message. Nil for the others.
	Details *ErrorDetails `json:"details,omitempty"`
}

// ErrorDetails are the facts behind an [Error]. Which are set depends on
// the reason.
type ErrorDetails struct {
	// Generation is the generation of the trial a revert waits for, for
	// ReasonTrialPending.
	Generation *int64 `json:"generation,omitempty"`
	// EndsAt is when the host undoes that trial, for ReasonTrialPending:
	// after it, discover the target and revert again.
	EndsAt *time.Time `json:"endsAt,omitempty"`
	// Trials are the IDs of the unfinished trials, for
	// ReasonUnfinishedTrial.
	Trials []string `json:"trials,omitempty"`
}

// Error returns the message.
func (e *Error) Error() string {
	return e.Message
}

// ReasonOf returns the reason of the first *Error in err's chain, or
// ReasonInternal when there is none and err is not nil, or "" for nil.
func ReasonOf(err error) Reason {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Reason
	}
	return ReasonInternal
}

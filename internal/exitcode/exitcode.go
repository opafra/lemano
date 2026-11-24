// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package exitcode holds the exit codes of lemano and of the programs that
// extend it, and the mapping between them and the reasons of the API, so
// that one failure has one code whichever program reports it.
package exitcode

import (
	"fmt"

	"github.com/opafra/lemano/api/v1alpha1"
)

// Exit codes. When several targets fail for different reasons, the
// highest failure code is returned. New codes may be added in later
// versions; a script must treat any code it does not know as a failure.
const (
	// OK: the command did what it was asked.
	OK = 0
	// Error: any failure without a code of its own.
	Error = 1
	// Usage: the command line is wrong (unknown command or flag,
	// missing argument, invalid selector).
	Usage = 2
	// Connection: a target could not be reached (network,
	// authentication, credential, connect timeout).
	Connection = 3
	// Identity: a target is not the host it was pinned as: unknown or
	// changed host key, fingerprint mismatch, or changed machine identity.
	Identity = 4
	// Lock: another command holds a target's lock.
	Lock = 5
	// Integrity: recorded history does not verify or is corrupt.
	Integrity = 6
	// Partial: a pass completed but could not read everything, or a
	// revert did not apply every change.
	Partial = 7
	// Changed: with --detailed-exitcode, something was written, drifted,
	// missing or forgotten, and nothing failed. Any failure (1 to 7, 9,
	// 130) takes precedence, so a change never hides one.
	Changed = 8
	// Confirmation: a revert would write and nobody can approve it: it
	// showed its plan, wrote nothing, and the hint holds the command that
	// approves it.
	Confirmation = 9
	// Interrupted: the command was interrupted (Ctrl-C), as 128 plus
	// SIGINT.
	Interrupted = 130
)

// ForReason returns the exit code of an API error reason.
func ForReason(r v1alpha1.Reason) int {
	switch r {
	case "":
		return OK
	case v1alpha1.ReasonInvalid, v1alpha1.ReasonTrialPending, v1alpha1.ReasonUnfinishedTrial,
		v1alpha1.ReasonNoUnfinishedTrial:
		return Usage
	case v1alpha1.ReasonUnreachable:
		return Connection
	case v1alpha1.ReasonHostKeyUnknown, v1alpha1.ReasonHostKeyChanged, v1alpha1.ReasonHostKeyUnexpected,
		v1alpha1.ReasonFingerprintMismatch, v1alpha1.ReasonIdentityChanged:
		return Identity
	case v1alpha1.ReasonLockHeld:
		return Lock
	case v1alpha1.ReasonIntegrity:
		return Integrity
	case v1alpha1.ReasonPartial:
		return Partial
	case v1alpha1.ReasonConfirmationRequired:
		return Confirmation
	case v1alpha1.ReasonCanceled:
		return Interrupted
	default:
		return Error
	}
}

// Hint returns what the operator can do about an error, or "".
func Hint(e *v1alpha1.Error) string {
	switch e.Reason {
	case v1alpha1.ReasonHostKeyUnknown:
		fp := ""
		if e.HostKey != nil && e.HostKey.Fingerprint != "" {
			fp = " (" + e.HostKey.Fingerprint + ")"
		}
		if e.JumpHost != "" {
			return "the key" + fp + " is jump host " + e.JumpHost + "'s; check the fingerprint with its administrator, then rerun with --accept-new-host-key to pin it"
		}
		return "check the fingerprint" + fp + " with the host's administrator, then rerun with --accept-new-host-key to pin it"
	case v1alpha1.ReasonHostKeyChanged:
		if e.HostKey != nil && e.Target != "" && e.JumpHost != "" {
			return fmt.Sprintf("if the change of jump host %s is expected, pin its new key: lemano target rekey %s --jump %s --fingerprint %s", e.JumpHost, e.Target, e.JumpHost, e.HostKey.Fingerprint)
		}
		if e.HostKey != nil && e.Target != "" {
			return fmt.Sprintf("if the change is expected, pin the new key: lemano target rekey %s --fingerprint %s", e.Target, e.HostKey.Fingerprint)
		}
		return "if the change is expected, pin the new key with: lemano target rekey <name> --fingerprint SHA256:..."
	case v1alpha1.ReasonHostKeyUnexpected:
		return "check the host's key with its administrator, then correct spec.connector.hostKey in the target file; if a key pinned earlier is wrong, replace it with: lemano target rekey <name> --fingerprint SHA256:..."
	case v1alpha1.ReasonLockHeld:
		if e.Target != "" {
			return fmt.Sprintf("if that command is no longer running, release the lock: lemano unlock %s --force", e.Target)
		}
	}
	return ""
}

// ReasonFor returns the reason of a failure that has an exit code and no
// API error.
func ReasonFor(code int) v1alpha1.Reason {
	switch code {
	case Usage:
		return v1alpha1.ReasonInvalid
	case Connection:
		return v1alpha1.ReasonUnreachable
	case Identity:
		return v1alpha1.ReasonIdentityChanged
	case Lock:
		return v1alpha1.ReasonLockHeld
	case Integrity:
		return v1alpha1.ReasonIntegrity
	case Partial:
		return v1alpha1.ReasonPartial
	case Confirmation:
		return v1alpha1.ReasonConfirmationRequired
	case Interrupted:
		return v1alpha1.ReasonCanceled
	}
	return v1alpha1.ReasonInternal
}

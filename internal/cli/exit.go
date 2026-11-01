// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/encode"
)

// Exit codes. When several targets fail for different reasons, the
// highest failure code is returned. New codes may be added in later versions; a
// script must treat any code it does not know as a failure.
const (
	// ExitOK: the command did what it was asked.
	ExitOK = 0
	// ExitError: any failure without a code of its own.
	ExitError = 1
	// ExitUsage: the command line is wrong (unknown command or flag,
	// missing argument, invalid selector).
	ExitUsage = 2
	// ExitConnection: a target could not be reached (network,
	// authentication, credential, connect timeout).
	ExitConnection = 3
	// ExitIdentity: a target is not the host it was pinned as: unknown or
	// changed host key, fingerprint mismatch, or changed machine identity.
	ExitIdentity = 4
	// ExitLock: another command holds a target's lock.
	ExitLock = 5
	// ExitIntegrity: recorded history does not verify or is corrupt.
	ExitIntegrity = 6
	// ExitPartial: a pass completed but could not read everything (result
	// partial: a stream cut off, a timeout, or facts it could not read).
	// Privilege gaps on a target with privilege user are not read by
	// design and never give this code. A revert gives it when a change
	// was not applied (a file changed since the preview, a failed check).
	ExitPartial = 7
	// ExitChanged: with --detailed-exitcode, discover wrote at least one
	// generation and nothing failed, or summary found a target that
	// needs attention. Any failure (1 to 7, 9, 130) takes
	// precedence, so a change never hides one.
	ExitChanged = 8
	// ExitConfirmation: a revert would write and nobody can approve it: it
	// showed its plan, wrote nothing, and the hint holds the command that
	// approves it.
	ExitConfirmation = 9
	// ExitInterrupted: the command was interrupted (Ctrl-C), as 128 plus
	// SIGINT.
	ExitInterrupted = 130
)

// codeFor returns the exit code of an API error reason.
func codeFor(r v1alpha1.Reason) int {
	switch r {
	case "":
		return ExitOK
	case v1alpha1.ReasonInvalid:
		return ExitUsage
	case v1alpha1.ReasonUnreachable:
		return ExitConnection
	case v1alpha1.ReasonHostKeyUnknown, v1alpha1.ReasonHostKeyChanged,
		v1alpha1.ReasonFingerprintMismatch, v1alpha1.ReasonIdentityChanged:
		return ExitIdentity
	case v1alpha1.ReasonLockHeld:
		return ExitLock
	case v1alpha1.ReasonIntegrity:
		return ExitIntegrity
	case v1alpha1.ReasonPartial:
		return ExitPartial
	case v1alpha1.ReasonConfirmationRequired:
		return ExitConfirmation
	case v1alpha1.ReasonCanceled:
		return ExitInterrupted
	default:
		return ExitError
	}
}

// usageError is a mistake on the command line.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// exitError carries an exit code for a failure already reported, such as
// a discover in which some targets failed.
type exitError struct {
	code int
	msg  string
	// reason, if not empty, is the reason of the error object of -o json;
	// otherwise it follows from the code.
	reason v1alpha1.Reason
	// target and hint complete the error object of -o json.
	target, hint string
}

func (e *exitError) Error() string { return e.msg }

// hintedError is an error with a hint of its own: what to run next.
type hintedError struct {
	err  error
	hint string
}

func (e *hintedError) Error() string { return e.err.Error() }
func (e *hintedError) Unwrap() error { return e.err }

// reasonForCode is the reason of a failure that has an exit code and no
// API error.
func reasonForCode(code int) v1alpha1.Reason {
	switch code {
	case ExitUsage:
		return v1alpha1.ReasonInvalid
	case ExitConnection:
		return v1alpha1.ReasonUnreachable
	case ExitIdentity:
		return v1alpha1.ReasonIdentityChanged
	case ExitLock:
		return v1alpha1.ReasonLockHeld
	case ExitIntegrity:
		return v1alpha1.ReasonIntegrity
	case ExitPartial:
		return v1alpha1.ReasonPartial
	case ExitConfirmation:
		return v1alpha1.ReasonConfirmationRequired
	case ExitInterrupted:
		return v1alpha1.ReasonCanceled
	}
	return v1alpha1.ReasonInternal
}

// exitCode returns the code for an error a command returned.
func exitCode(err error) int {
	var ue *usageError
	var ee *exitError
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &ee):
		return ee.code
	case errors.As(err, &ue):
		return ExitUsage
	}
	return codeFor(v1alpha1.ReasonOf(err))
}

// hint returns what the operator can do about an error, or "".
func hint(e *v1alpha1.Error) string {
	switch e.Reason {
	case v1alpha1.ReasonHostKeyUnknown:
		if e.JumpHost != "" {
			return "the key is jump host " + e.JumpHost + "'s; check the fingerprint with its administrator, then rerun with --accept-new-host-key to pin it"
		}
		return "check the fingerprint with the host's administrator, then rerun with --accept-new-host-key to pin it"
	case v1alpha1.ReasonHostKeyChanged:
		if e.HostKey != nil && e.Target != "" && e.JumpHost != "" {
			return fmt.Sprintf("if the change of jump host %s is expected, pin its new key: lemano target rekey %s --jump %s --fingerprint %s", e.JumpHost, e.Target, e.JumpHost, e.HostKey.Fingerprint)
		}
		if e.HostKey != nil && e.Target != "" {
			return fmt.Sprintf("if the change is expected, pin the new key: lemano target rekey %s --fingerprint %s", e.Target, e.HostKey.Fingerprint)
		}
		return "if the change is expected, pin the new key with: lemano target rekey <name> --fingerprint SHA256:..."
	case v1alpha1.ReasonLockHeld:
		if e.Target != "" {
			return fmt.Sprintf("if that command is no longer running, release the lock: lemano unlock %s --force", e.Target)
		}
	}
	return ""
}

// hintOf returns the hint of an error: its own, else the one its reason
// calls for, or "".
func hintOf(err error) string {
	var he *hintedError
	if errors.As(err, &he) {
		return he.hint
	}
	var ee *exitError
	if errors.As(err, &ee) && ee.hint != "" {
		return ee.hint
	}
	var ae *v1alpha1.Error
	if errors.As(err, &ae) {
		return hint(ae)
	}
	return ""
}

// printError writes an error to w, with a hint when there is one.
func printError(w io.Writer, prefix string, err error) {
	_, _ = fmt.Fprintf(w, "error: %s%s\n", prefix, err)
	if h := hintOf(err); h != "" {
		_, _ = fmt.Fprintf(w, "hint: %s\n", h)
	}
}

// errorBody describes a failure for the error object of -o json.
func errorBody(err error, code int) encode.ErrorBody {
	b := encode.ErrorBody{Message: err.Error(), ExitCode: code, Hint: hintOf(err)}
	var ee *exitError
	var ae *v1alpha1.Error
	switch {
	case errors.As(err, &ee) && ee.reason != "":
		b.Reason = string(ee.reason)
	case errors.As(err, &ee):
		b.Reason = string(reasonForCode(code))
	case errors.As(err, &ae):
		b.Reason = string(ae.Reason)
	default:
		b.Reason = string(reasonForCode(code))
	}
	if errors.As(err, &ae) {
		b.Target = ae.Target
	}
	if ee != nil && ee.target != "" {
		b.Target = ee.target
	}
	if code == ExitUsage && b.Hint == "" {
		b.Hint = "Run 'lemano --help' for usage."
	}
	return b
}

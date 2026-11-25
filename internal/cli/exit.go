// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/encode"
	"github.com/opafra/lemano/internal/exitcode"
)

// Exit codes, as lemano and lemano ansible share them (see package
// exitcode for what each means).
const (
	ExitOK           = exitcode.OK
	ExitError        = exitcode.Error
	ExitUsage        = exitcode.Usage
	ExitConnection   = exitcode.Connection
	ExitIdentity     = exitcode.Identity
	ExitLock         = exitcode.Lock
	ExitIntegrity    = exitcode.Integrity
	ExitPartial      = exitcode.Partial
	ExitChanged      = exitcode.Changed
	ExitConfirmation = exitcode.Confirmation
	ExitInterrupted  = exitcode.Interrupted
)

// codeFor returns the exit code of an API error reason.
func codeFor(r v1alpha1.Reason) int { return exitcode.ForReason(r) }

// reasonForCode is the reason of a failure that has an exit code and no
// API error.
func reasonForCode(code int) v1alpha1.Reason { return exitcode.ReasonFor(code) }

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
func hint(e *v1alpha1.Error) string { return exitcode.Hint(e) }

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
	st := styleOf(w)
	_, _ = fmt.Fprintf(w, "%s %s%s\n", st.Red("error:"), prefix, err)
	if h := hintOf(err); h != "" {
		_, _ = fmt.Fprintf(w, "%s %s\n", st.Bold("hint:"), h)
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
		if ae.Details != nil {
			b.Details = ae.Details
		}
	}
	if ee != nil && ee.target != "" {
		b.Target = ee.target
	}
	if code == ExitUsage && b.Hint == "" {
		b.Hint = "Run 'lemano --help' for usage."
	}
	return b
}

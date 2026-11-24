// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
)

// The errors below refuse a revert or an end-trial for a reason a script
// can act on without reading the message: each is its own reason, with
// the facts as data. They are invalid requests too, so they exit as one.

// trialPendingError refuses a revert on a target whose trial window is
// still open: the host undoes the trial when the window ends.
type trialPendingError struct {
	target     string
	generation int64
	endsAt     time.Time
}

func (e *trialPendingError) Error() string {
	return fmt.Sprintf("%v: a trial on %s (generation %d) is not confirmed; the host undoes it at %s. Run lemano discover %s after that, then revert again",
		ErrInvalid, e.target, e.generation, e.endsAt.UTC().Format(time.RFC3339), e.target)
}

// Is makes errors.Is(err, ErrInvalid) true.
func (e *trialPendingError) Is(target error) bool { return target == ErrInvalid }

// unfinishedTrialError refuses a revert, or an end-trial that names no
// trial, while trials are left on the host with nothing to finish them.
type unfinishedTrialError struct {
	target string
	ids    []string
	// endTrial is set for an end-trial that has to be told which trial.
	endTrial bool
}

func (e *unfinishedTrialError) Error() string {
	if e.endTrial {
		return fmt.Sprintf("%v: target %s has several unfinished trials (%s): name one with --trial",
			ErrInvalid, e.target, strings.Join(e.ids, " "))
	}
	return fmt.Sprintf("%v: an unfinished trial is on %s (%s); finish it first with: lemano target end-trial %s --undo or --keep",
		ErrInvalid, e.target, strings.Join(e.ids, " "), e.target)
}

// Is makes errors.Is(err, ErrInvalid) true.
func (e *unfinishedTrialError) Is(target error) bool { return target == ErrInvalid }

// noUnfinishedTrialError refuses an end-trial on a target with no
// unfinished trial.
type noUnfinishedTrialError struct{ target string }

func (e *noUnfinishedTrialError) Error() string {
	return fmt.Sprintf("%v: target %s has no unfinished trial; discover it first if one was left on the host", ErrInvalid, e.target)
}

// Is makes errors.Is(err, ErrInvalid) true.
func (e *noUnfinishedTrialError) Is(target error) bool { return target == ErrInvalid }

// trialAPIError sets the reason, target and details of a trial refusal on
// e; it reports whether err is one.
func trialAPIError(err error, e *v1alpha1.Error) bool {
	var (
		pending    *trialPendingError
		unfinished *unfinishedTrialError
		none       *noUnfinishedTrialError
	)
	switch {
	case errors.As(err, &pending):
		e.Reason, e.Target = v1alpha1.ReasonTrialPending, pending.target
		endsAt := pending.endsAt.UTC()
		e.Details = &v1alpha1.ErrorDetails{Generation: &pending.generation, EndsAt: &endsAt}
	case errors.As(err, &unfinished):
		e.Reason, e.Target = v1alpha1.ReasonUnfinishedTrial, unfinished.target
		e.Details = &v1alpha1.ErrorDetails{Trials: slices.Clone(unfinished.ids)}
	case errors.As(err, &none):
		e.Reason, e.Target = v1alpha1.ReasonNoUnfinishedTrial, none.target
	default:
		return false
	}
	return true
}

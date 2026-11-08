// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import (
	"fmt"
	"regexp"
	"time"
	"unicode"
	"unicode/utf8"
)

// The phases of an outside run.
const (
	RunBefore = "before"
	RunAfter  = "after"
)

// The bounds of an outside run's description. What another tool sends is
// kept in the generation, so it stays small.
const (
	MaxRunIDLength    = 128
	MaxRunTitleLength = 256
	MaxRunMeta        = 32
	MaxRunMetaKey     = 64
	MaxRunMetaValue   = 512
	MaxRunHints       = 4096
	MaxRunHintLength  = 4096
	MaxRunNoteLength  = 256
)

// The outcomes of an outside run on one host.
const (
	RunOutcomeOK          = "ok"
	RunOutcomeFailed      = "failed"
	RunOutcomeUnreachable = "unreachable"
)

// TriggerRun is the trigger of a generation read right after a run of
// another tool.
const TriggerRun = "run"

// ConfidenceRun is the confidence of a change found right after a run of
// another tool, by the pass that followed the pass taken just before it:
// the run made it, or something else did in the same short window.
const ConfidenceRun Confidence = "run"

// OutsideRun describes a run of another tool around which a discovery
// pass is taken: a configuration management run, a deployment. A pass
// before the run and a pass after it bound what the run changed. Lemano
// keeps Tool, ID, Title and Meta as given and never interprets them;
// Hints serve attribution only, never the diff.
//
// Nothing secret belongs here: the fields are stored in the generation
// as they are and shown by history.
type OutsideRun struct {
	// Tool names the tool: lowercase letters, digits and dashes.
	Tool string `json:"tool"`
	// ID identifies the run; the passes before and after it carry the
	// same ID.
	ID string `json:"id"`
	// Phase is RunBefore or RunAfter.
	Phase string `json:"phase"`
	// Title says what ran, in a few words, as history shows it.
	Title string `json:"title,omitempty"`
	// Unit is the tool's noun for one unit of its work, the thing a hint's
	// note names ("task"); history says "step" when it is empty. Lowercase
	// letters and spaces, at most 32 bytes.
	Unit string `json:"unit,omitempty"`
	// Meta holds what the tool records about the run, as text.
	Meta map[string]string `json:"meta,omitempty"`
	// Hints name, after the run, what the run itself changed.
	Hints []RunHint `json:"hints,omitempty"`
	// Outcome says how the run ended on this host, given with the phase
	// after the run: RunOutcomeOK, RunOutcomeFailed or RunOutcomeUnreachable.
	// Empty means not known (older generations, or a tool that does not
	// say).
	Outcome string `json:"outcome,omitempty"`
}

// RunHint names an object the run changed, by its identity
// ("Kind/identity") or by a path: a path stands for every object whose
// identity is that path or lies under it. Note says what in the run
// changed it.
type RunHint struct {
	Object string `json:"object,omitempty"`
	Path   string `json:"path,omitempty"`
	Note   string `json:"note"`
}

// RunAttribution is what an attribution of confidence run says about
// the run: the tool, the run's ID and title, and the notes of the hints
// that named the object, if any.
type RunAttribution struct {
	Tool  string   `json:"tool"`
	ID    string   `json:"id"`
	Title string   `json:"title,omitempty"`
	Notes []string `json:"notes,omitempty"`
}

// RunRef is the outside run a generation of trigger run records.
type RunRef struct {
	Tool  string            `json:"tool"`
	ID    string            `json:"id"`
	Title string            `json:"title,omitempty"`
	Unit  string            `json:"unit,omitempty"`
	Meta  map[string]string `json:"meta,omitempty"`
	// Outcome is how the run ended on the host: ok, failed or unreachable;
	// empty when not known.
	Outcome string `json:"outcome,omitempty"`
}

// RunPass is a pass taken right after a run of another tool, whether or
// not it wrote a generation: history lists them so that a run that
// changed nothing (Result unchanged, no Generation) can be told from a
// run that was not recorded (no entry at all), and a run whose pass
// failed (Result unreachable or partial, with Error) is seen too.
type RunPass struct {
	// PassID is the pass; StartedAt when it started.
	PassID    string    `json:"passId"`
	StartedAt time.Time `json:"startedAt"`
	// Tool, ID, Title and Unit describe the run as the tool did.
	Tool  string `json:"tool"`
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Unit  string `json:"unit,omitempty"`
	// By is who ran it, when known.
	By string `json:"by,omitempty"`
	// Outcome is how the run ended on the host: ok, failed or
	// unreachable; empty when not known.
	Outcome string `json:"outcome,omitempty"`
	// Result is the pass's result; Generation the generation it wrote,
	// nil when it wrote none.
	Result     PassResult `json:"result"`
	Generation *int64     `json:"generation,omitempty"`
	// Summary says the same in a few words, as history prints it.
	Summary string `json:"summary"`
}

var (
	toolName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	unitName = regexp.MustCompile(`^[a-z][a-z ]{0,31}$`)
)

// Validate checks that r is well formed and within its bounds.
func (r *OutsideRun) Validate() error {
	switch {
	case !toolName.MatchString(r.Tool):
		return fmt.Errorf("run tool %q: use 1 to 32 lowercase letters, digits and dashes", r.Tool)
	case r.Unit != "" && !unitName.MatchString(r.Unit):
		return fmt.Errorf("run unit %q: use 1 to 32 lowercase letters and spaces", r.Unit)
	case r.Phase != RunBefore && r.Phase != RunAfter:
		return fmt.Errorf("run phase %q: use %s or %s", r.Phase, RunBefore, RunAfter)
	case r.Phase == RunBefore && len(r.Hints) > 0:
		return fmt.Errorf("run hints are given after the run, not before it")
	case r.Outcome != "" && r.Phase != RunAfter:
		return fmt.Errorf("run outcome is given after the run, not before it")
	case r.Outcome != "" && r.Outcome != RunOutcomeOK && r.Outcome != RunOutcomeFailed && r.Outcome != RunOutcomeUnreachable:
		return fmt.Errorf("run outcome %q: use %s, %s or %s", r.Outcome, RunOutcomeOK, RunOutcomeFailed, RunOutcomeUnreachable)
	case len(r.Meta) > MaxRunMeta:
		return fmt.Errorf("run meta: %d entries, at most %d", len(r.Meta), MaxRunMeta)
	case len(r.Hints) > MaxRunHints:
		return fmt.Errorf("run hints: %d, at most %d", len(r.Hints), MaxRunHints)
	}
	if err := checkText("run ID", r.ID, 1, MaxRunIDLength); err != nil {
		return err
	}
	if err := checkText("run title", r.Title, 0, MaxRunTitleLength); err != nil {
		return err
	}
	for k, v := range r.Meta {
		if err := checkText("run meta key", k, 1, MaxRunMetaKey); err != nil {
			return err
		}
		if err := checkText("run meta value of "+k, v, 0, MaxRunMetaValue); err != nil {
			return err
		}
	}
	for i, h := range r.Hints {
		if (h.Object == "") == (h.Path == "") {
			return fmt.Errorf("run hint %d: give an object or a path, not both", i)
		}
		if err := checkText(fmt.Sprintf("run hint %d", i), h.Object+h.Path, 1, MaxRunHintLength); err != nil {
			return err
		}
		if err := checkText(fmt.Sprintf("run hint %d note", i), h.Note, 0, MaxRunNoteLength); err != nil {
			return err
		}
	}
	return nil
}

// checkText checks that s is valid UTF-8 without control characters and
// that its length in bytes is within [lo, hi]. The value itself is never
// echoed: what a tool sends could hold anything.
func checkText(what, s string, lo, hi int) error {
	if len(s) < lo || len(s) > hi {
		return fmt.Errorf("%s: %d bytes, want %d to %d", what, len(s), lo, hi)
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s: not valid UTF-8", what)
	}
	for _, c := range s {
		if unicode.IsControl(c) {
			return fmt.Errorf("%s: holds a control character", what)
		}
	}
	return nil
}

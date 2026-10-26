// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/opafra/lemano/internal/cond"
)

// Condition is a named state of an object that its status shows, such as
// LiveDiffersFromPersisted on a Sysctl.
type Condition struct {
	// Name is the condition's name, in UpperCamelCase.
	Name string
	// When is a CEL expression on the object's status; the condition
	// holds while it is true.
	When string
}

// Note is a remark about an object, shown while its expression is true.
type Note struct {
	// When is a CEL expression on the object's status.
	When string
	// Text is what the note says, with {expression} placeholders.
	Text string

	tpl cond.Template
}

// The statuses of an evaluated condition.
const (
	// ConditionTrue: the expression gave true. A condition that does not
	// hold is not listed.
	ConditionTrue = "True"
	// ConditionUnknown: the expression could not be evaluated on this
	// status (it names a field the object lacks, or it exceeded its cost
	// limit). Never hidden: a condition that cannot be judged is not
	// reported as absent.
	ConditionUnknown = "Unknown"
)

// The reasons of an unknown condition.
const (
	// ReasonEvaluationError: the expression failed on this status.
	ReasonEvaluationError = "EvaluationError"
	// ReasonCostLimit: the expression exceeded the cost limit.
	ReasonCostLimit = "CostLimitExceeded"
)

// ConditionResult is one condition of one object.
type ConditionResult struct {
	Name   string
	Status string
	// Reason and Message say why the condition is unknown.
	Reason  string
	Message string
}

// Evaluation is what a kind's conditions and notes say about one object.
type Evaluation struct {
	// Conditions are the conditions that hold or are unknown, in the
	// order the kind declares them.
	Conditions []ConditionResult
	// Notes are the notes that apply, in the order the kind declares them.
	Notes []string
	// Problems lists the notes that could not be evaluated.
	Problems []string
}

// HasExpressions reports whether the kind declares any condition or note.
func (k *Kind) HasExpressions() bool { return len(k.Conditions) > 0 || len(k.Notes) > 0 }

// Evaluate computes the kind's conditions and notes on the status of one
// object, as the store holds it (volatile fields are not stored, so the
// expressions cannot see them). The result is computed when it is shown
// and never stored.
func (k *Kind) Evaluate(ctx context.Context, env *cond.Env, status map[string]any) Evaluation {
	var out Evaluation
	for _, c := range k.Conditions {
		holds, err := env.Bool(ctx, c.When, status)
		switch {
		case err == nil && holds:
			out.Conditions = append(out.Conditions, ConditionResult{Name: c.Name, Status: ConditionTrue})
		case err == nil:
		case errors.Is(err, cond.ErrCost):
			out.Conditions = append(out.Conditions, ConditionResult{Name: c.Name, Status: ConditionUnknown, Reason: ReasonCostLimit, Message: err.Error()})
		default:
			out.Conditions = append(out.Conditions, ConditionResult{Name: c.Name, Status: ConditionUnknown, Reason: ReasonEvaluationError, Message: err.Error()})
		}
	}
	for i, n := range k.Notes {
		holds, err := env.Bool(ctx, n.When, status)
		if err != nil {
			out.Problems = append(out.Problems, fmt.Sprintf("note %d: %v", i+1, err))
			continue
		}
		if !holds {
			continue
		}
		text, err := env.Render(ctx, n.tpl, status)
		if err != nil {
			out.Problems = append(out.Problems, fmt.Sprintf("note %d: %v", i+1, err))
			continue
		}
		out.Notes = append(out.Notes, text)
	}
	return out
}

// checkEnv is the environment declarations are checked in. It has no
// store key, which only evaluation needs.
var checkEnv = sync.OnceValues(func() (*cond.Env, error) { return cond.New(nil) })

// compileExpressions checks the conditions and notes of a declaration:
// every expression compiles and gives the right type, names only fields
// of the status schema, and none of those is volatile (the store has no
// value for it, so the expression could never see it).
func compileExpressions(d declaration, status fieldType) ([]Condition, []Note, error) {
	env, err := checkEnv()
	if err != nil {
		return nil, nil, err
	}
	check := func(what, src string, want cond.Result) error {
		refs, err := env.Check(src, want)
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		for _, f := range refs {
			if slices.Contains(d.Fields.Volatile, f) {
				return fmt.Errorf("%s: status.%s is volatile: it is never stored, so an expression cannot see it", what, f)
			}
			if _, ok := status.props[f]; !ok {
				return fmt.Errorf("%s: status.%s is not a status field of schema.json", what, f)
			}
		}
		return nil
	}
	var (
		conds []Condition
		notes []Note
		seen  = map[string]bool{}
	)
	for _, c := range d.Conditions {
		if seen[c.Name] {
			return nil, nil, fmt.Errorf("condition %s is declared twice", c.Name)
		}
		seen[c.Name] = true
		if err := check("condition "+c.Name, c.When, cond.Bool); err != nil {
			return nil, nil, err
		}
		conds = append(conds, Condition(c))
	}
	for i, n := range d.Notes {
		what := fmt.Sprintf("note %d", i+1)
		if err := check(what, n.When, cond.Bool); err != nil {
			return nil, nil, err
		}
		tpl, err := cond.ParseTemplate(n.Text)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: text: %w", what, err)
		}
		for _, src := range tpl.Exprs() {
			if err := check(what+" placeholder {"+src+"}", src, cond.Text); err != nil {
				return nil, nil, err
			}
		}
		notes = append(notes, Note{When: n.When, Text: n.Text, tpl: tpl})
	}
	return conds, notes, nil
}

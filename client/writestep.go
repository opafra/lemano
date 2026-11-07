// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"
	"fmt"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/engine"
	"github.com/opafra/lemano/internal/writestep"
)

// writeStep runs a revert's write step with the writestep package: the
// engine says what to write, writestep builds the script and reads the
// host's answers.
type writeStep struct{}

var _ engine.WriteStep = writeStep{}

func (writeStep) NewTrialID() (string, error) { return writestep.NewTrialID() }

func (writeStep) Run(ctx context.Context, sess connector.Session, req engine.WriteRequest, sudo connector.SudoMode) ([]engine.WriteAnswer, error) {
	r := writestep.Request{Helpers: req.Helpers, Timeout: req.Timeout}
	if req.Trial != nil {
		r.Trial = &writestep.Trial{ID: req.Trial.ID, Window: req.Trial.Window}
	}
	for _, c := range req.Changes {
		var ch writestep.Change
		switch c.Op {
		case byte(writestep.OpWrite):
			ch = writestep.Write{Path: c.Subject, Content: c.Content, Mode: c.Mode, Owner: c.Owner, Group: c.Group, Expect: c.Expect, Validator: c.Validator}
		case byte(writestep.OpDelete):
			ch = writestep.Delete{Path: c.Subject, Expect: c.Expect}
		case byte(writestep.OpSysctl):
			ch = writestep.Sysctl{Key: c.Subject, Value: c.Value}
		case byte(writestep.OpReload):
			ch = writestep.Reload{Unit: c.Subject, Port: c.Port, Address: c.Address}
		default:
			return nil, fmt.Errorf("write step: unknown operation %q", c.Op)
		}
		r.Changes = append(r.Changes, ch)
	}
	res, err := writestep.Run(ctx, sess, r, sudo)
	if err != nil {
		return nil, err
	}
	out := make([]engine.WriteAnswer, 0, len(res.Answers))
	for _, a := range res.Answers {
		out = append(out, answer(a))
	}
	return out, nil
}

func (writeStep) Confirm(ctx context.Context, sess connector.Session, trialID string, sudo connector.SudoMode) (engine.WriteAnswer, error) {
	a, err := writestep.Confirm(ctx, sess, trialID, sudo)
	return answer(a), err
}

func (writeStep) Undo(ctx context.Context, sess connector.Session, trialID string, sudo connector.SudoMode) (engine.WriteAnswer, error) {
	a, err := writestep.Undo(ctx, sess, trialID, sudo)
	return answer(a), err
}

func answer(a writestep.Answer) engine.WriteAnswer {
	return engine.WriteAnswer{Op: byte(a.Op), Subject: a.Subject, Status: string(a.Status), SHA256: a.SHA256, Reason: a.Reason, UndoIn: a.UndoIn}
}

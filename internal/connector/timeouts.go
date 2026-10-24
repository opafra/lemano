// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"context"
	"fmt"
	"time"
)

// Default timeouts. The connection timeout is short enough to report an
// unreachable host quickly; the command and pass limits keep one stuck
// host from holding a discovery run.
const (
	DefaultConnectTimeout = 10 * time.Second
	DefaultCommandTimeout = 60 * time.Second
	DefaultPassTimeout    = 10 * time.Minute
)

// Timeouts bounds the work on one target. A zero field takes its default.
type Timeouts struct {
	// Connect bounds the TCP connection, key exchange and authentication.
	Connect time.Duration
	// Command bounds one script run.
	Command time.Duration
	// Pass bounds everything from Open to the last script.
	Pass time.Duration
}

// WithDefaults returns t with each zero field set to its default.
func (t Timeouts) WithDefaults() Timeouts {
	if t.Connect == 0 {
		t.Connect = DefaultConnectTimeout
	}
	if t.Command == 0 {
		t.Command = DefaultCommandTimeout
	}
	if t.Pass == 0 {
		t.Pass = DefaultPassTimeout
	}
	return t
}

// Validate rejects negative timeouts.
func (t Timeouts) Validate() error {
	for _, f := range []struct {
		name string
		d    time.Duration
	}{{"connect", t.Connect}, {"command", t.Command}, {"pass", t.Pass}} {
		if f.d < 0 {
			return fmt.Errorf("%s timeout %s is negative", f.name, f.d)
		}
	}
	return nil
}

// WithTimeout returns a context that ends after limit with a
// [*TimeoutError] for phase as its cause, so that [context.Cause] tells a
// connector's own timeout apart from the caller's cancellation.
func WithTimeout(ctx context.Context, phase Phase, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, limit, &TimeoutError{Phase: phase, Limit: limit})
}

// WithDeadline is [WithTimeout] for an absolute deadline, such as the end
// of a pass. limit is the configured duration, reported in the error.
func WithDeadline(ctx context.Context, phase Phase, deadline time.Time, limit time.Duration) (context.Context, context.CancelFunc) {
	return context.WithDeadlineCause(ctx, deadline, &TimeoutError{Phase: phase, Limit: limit})
}

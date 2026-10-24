// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/opafra/lemano/internal/engine"
	"github.com/opafra/lemano/internal/store"
)

// newLocker returns the per-target locker the engine uses on store s.
//
// The locker here is local to this process: it keeps two passes of one
// run off the same target, but not two processes. The store-backed lock,
// shared by every process that opens the store, replaces it.
func newLocker(_ *store.Store, engineVersion string) engine.Locker {
	return &processLocker{held: map[string]engine.Holder{}, version: engineVersion}
}

// processLocker hands out per-target locks within one process.
type processLocker struct {
	mu      sync.Mutex
	held    map[string]engine.Holder
	version string
	next    int
}

type processLock struct {
	l      *processLocker
	target string
	h      engine.Holder
}

func (pl *processLock) Holder() engine.Holder { return pl.h }

func (pl *processLock) Release(context.Context) error {
	pl.l.mu.Lock()
	defer pl.l.mu.Unlock()
	if cur, ok := pl.l.held[pl.target]; ok && cur.ID == pl.h.ID {
		delete(pl.l.held, pl.target)
	}
	return nil
}

func (l *processLocker) Acquire(_ context.Context, target, command string) (engine.Lock, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if h, ok := l.held[target]; ok {
		return nil, &engine.LockHeldError{Target: target, Holder: h}
	}
	l.next++
	host, _ := os.Hostname()
	h := engine.Holder{
		ID:            "lock-" + strconv.Itoa(os.Getpid()) + "-" + strconv.Itoa(l.next),
		User:          actor(),
		Hostname:      host,
		PID:           os.Getpid(),
		Command:       command,
		EngineVersion: l.version,
		AcquiredAt:    time.Now().UTC(),
	}
	l.held[target] = h
	return &processLock{l: l, target: target, h: h}, nil
}

func (l *processLocker) ForceUnlock(_ context.Context, target string) (engine.Holder, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, ok := l.held[target]
	if !ok {
		return engine.Holder{}, fmt.Errorf("%s: %w", target, engine.ErrNotLocked)
	}
	delete(l.held, target)
	return h, nil
}

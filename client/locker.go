// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/opafra/lemano/internal/engine"
	"github.com/opafra/lemano/internal/lock"
	"github.com/opafra/lemano/internal/store"
)

// newLocker returns the per-target locker the engine uses on store s: the
// store's locks table, shared by every process that opens the store.
func newLocker(s *store.Store, engineVersion string, log *slog.Logger) engine.Locker {
	return storeLocker{l: lock.New(s, lock.Options{Logger: log, EngineVersion: engineVersion})}
}

// storeLocker adapts the lock package to the engine's Locker, translating
// its errors into the engine's own.
type storeLocker struct{ l lock.Locker }

type storeLock struct{ l lock.Lock }

func (k storeLock) Holder() engine.Holder { return engine.Holder(k.l.Holder()) }

func (k storeLock) Release(ctx context.Context) error { return k.l.Release(ctx) }

func (s storeLocker) Acquire(ctx context.Context, target, command string) (engine.Lock, error) {
	l, err := s.l.Acquire(ctx, target, command)
	if err != nil {
		return nil, lockError(err)
	}
	return storeLock{l: l}, nil
}

func (s storeLocker) ForceUnlock(ctx context.Context, target string) (engine.Holder, error) {
	h, err := s.l.ForceUnlock(ctx, target)
	if errors.Is(err, lock.ErrNotLocked) {
		return engine.Holder{}, fmt.Errorf("%s: %w", target, engine.ErrNotLocked)
	}
	if err != nil {
		return engine.Holder{}, lockError(err)
	}
	return engine.Holder(h), nil
}

func lockError(err error) error {
	var held *lock.HeldError
	if errors.As(err, &held) {
		return &engine.LockHeldError{Target: held.Target, Holder: engine.Holder(held.Holder),
			OtherPIDNamespace: held.OtherPIDNamespace}
	}
	return err
}

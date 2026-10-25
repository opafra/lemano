// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
	"context"
	"errors"
	"log/slog"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/engine"
	"github.com/opafra/lemano/internal/store"
)

// NewTestLocal returns a local client that reaches targets through conn
// and takes locks from locker, for the tests of this package.
func NewTestLocal(opts Options, conn connector.Connector, rekeyer engine.Rekeyer, locker engine.Locker) (Interface, error) {
	l, err := newLocal(opts)
	if err != nil {
		return nil, err
	}
	l.connect = func(string, bool) (connector.Connector, error) { return conn, nil }
	if rekeyer != nil {
		l.rekeyer = func(string) (engine.Rekeyer, error) { return rekeyer, nil }
	}
	if locker != nil {
		l.newLocker = func(*store.Store, string, *slog.Logger) engine.Locker { return locker }
	}
	return l, nil
}

// HoldLock takes target's lock as another process would, through a second
// handle on the store that opts name, and returns a function that closes
// that handle without releasing the lock.
func HoldLock(ctx context.Context, opts Options, target string) (func(), error) {
	l, err := newLocal(opts)
	if err != nil {
		return nil, err
	}
	if _, err := l.engine(ctx); err != nil {
		return nil, err
	}
	if _, err := newLocker(l.store, "test", nil).Acquire(ctx, target, "discover"); err != nil {
		_ = l.store.Close()
		return nil, err
	}
	return func() { _ = l.store.Close() }, nil
}

// LockHeld reports whether target's lock is held, as another process
// would see it, through a second handle on the store that opts name.
func LockHeld(ctx context.Context, opts Options, target string) (bool, error) {
	l, err := newLocal(opts)
	if err != nil {
		return false, err
	}
	if _, err := l.engine(ctx); err != nil {
		return false, err
	}
	defer func() { _ = l.store.Close() }()
	_, err = l.store.LockHolder(ctx, target)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client

import (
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
		l.newLocker = func(*store.Store, string) engine.Locker { return locker }
	}
	return l, nil
}

// NewProcessLocker returns the locker local clients use today.
func NewProcessLocker() engine.Locker {
	return newLocker(nil, "test")
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"errors"
	"fmt"
)

// Errors returned by this package, to be tested with errors.Is. Their text
// never includes key material or the content of a blob.
var (
	// ErrNoStore means that no store exists at the path given to Open.
	ErrNoStore = errors.New("no store at this path")

	// ErrStoreExists means that Create found something already at the
	// path.
	ErrStoreExists = errors.New("a file already exists at the store path")

	// ErrNotStore means that the file is an SQLite database but not a
	// Lemano store, or a store whose creation never finished.
	ErrNotStore = errors.New("not a Lemano store")

	// ErrNewerSchema means that the store was written by a newer version
	// of Lemano. It is never opened, so that an older binary cannot
	// misread or damage it. The error is a *SchemaError.
	ErrNewerSchema = errors.New("store schema is newer than this version of Lemano supports")

	// ErrNotFound means that a requested target, generation, object, blob
	// or pass is not in the store.
	ErrNotFound = errors.New("not found")

	// ErrCorrupt means that a stored record does not match its hash or is
	// not in the form this package writes. Verify reports where a chain
	// first breaks; reads return ErrCorrupt for the record they read.
	ErrCorrupt = errors.New("stored record is corrupt")

	// ErrInvalid means that a value handed to the store is not one it can
	// record, such as a generation with an unknown trigger.
	ErrInvalid = errors.New("invalid record")
)

// SchemaError reports a store whose schema version this binary does not
// support. It matches ErrNewerSchema with errors.Is.
type SchemaError struct {
	// Have is the store's schema version (PRAGMA user_version).
	Have int
	// Supported is the newest schema version this binary knows.
	Supported int
}

func (e *SchemaError) Error() string {
	return fmt.Sprintf("store schema version %d is newer than version %d, the newest this version of Lemano supports; use a newer Lemano", e.Have, e.Supported)
}

// Is makes errors.Is(err, ErrNewerSchema) true.
func (e *SchemaError) Is(target error) bool {
	return target == ErrNewerSchema
}

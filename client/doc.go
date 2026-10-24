// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package client is how the command-line tool, and any other program,
// reaches the Lemano engine.
//
// [Interface] lists what a client can do, with the request and response
// types of package api/v1alpha1. [NewLocal] returns a client that runs
// the engine in the same process, on the local store; a client that talks
// to an engine over the network can implement the same interface later.
//
// The local client does the work that belongs to the caller's side: it
// finds the store, the key
// and the known hosts file (flags first, then LEMANO_STORE and
// LEMANO_PASSPHRASE, then the XDG locations) and it loads target files.
// Every error it returns is a *v1alpha1.Error.
package client

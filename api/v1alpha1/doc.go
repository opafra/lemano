// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package v1alpha1 holds the types of Lemano's API boundary, version
// v1alpha1: the requests a client sends to the engine, the responses it
// gets back, and the errors it can receive.
//
// The command-line tool depends on this package and on package client
// only, never on the engine's internals. The client in use today calls
// the engine in the same process; a network client can later carry the
// same types. JSON field names are part of the contract: they are what
// `-o json` and `-o yaml` print, so they only change with a new version
// of this package.
//
// Objects that users also write as files, such as [Target], take the KRM
// shape (apiVersion, kind, metadata, spec, status), as Kubernetes objects
// do. Other responses are plain structures.
//
// Errors are returned as [*Error], which carries a [Reason] that callers
// test instead of matching message text; [ReasonOf] extracts it.
package v1alpha1

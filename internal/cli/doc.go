// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package cli is Lemano's command-line tool: one file per command, built
// with cobra. It reaches the engine only through package client, with the
// types of package api/v1alpha1, and never imports the engine's own
// packages; a linter rule enforces that.
//
// Data goes to standard output, as tables for people or as JSON or YAML
// with -o for programs; messages and errors go to standard error. The
// exit code says what kind of failure happened (see [ExitOK] and the
// codes after it), so scripts can tell an unreachable host from a held
// lock or a broken history.
package cli

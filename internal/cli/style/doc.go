// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package style colours the text the CLI prints for people. It writes
// ANSI SGR codes itself and decides, for each output stream, whether to
// write them at all: never to a pipe or a file, and never in the machine
// formats (the callers only style text meant for people).
package style

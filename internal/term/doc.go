// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package term asks for a password on the controlling terminal, with echo
// turned off. Without a terminal it fails rather than read a password
// that would show on the screen or come from a pipe. It also tells
// whether a file is a terminal, so a command asks a question only where
// someone can answer it.
package term

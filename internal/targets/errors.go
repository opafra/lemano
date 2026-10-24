// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"fmt"
	"strings"
)

// Error is one problem found in a target file, located so that a user can
// go to it.
type Error struct {
	// File is the file the problem is in, as it was given to Load or Parse.
	File string
	// Line and Column are 1-based. Line is 0 when the problem has no
	// position, for example a file that cannot be read.
	Line   int
	Column int
	// Path names the field, for example spec.connector.port or
	// metadata.labels["os.version"]. It is empty for a problem with the
	// whole file or document.
	Path string
	// Message says what is wrong and, where it helps, what is expected. It
	// never repeats a value that could be a secret.
	Message string
}

// Error formats the problem as file:line:column: path: message, the form
// editors and terminals make clickable.
func (e *Error) Error() string {
	var sb strings.Builder
	sb.WriteString(e.File)
	if e.Line > 0 {
		fmt.Fprintf(&sb, ":%d", e.Line)
		if e.Column > 0 {
			fmt.Fprintf(&sb, ":%d", e.Column)
		}
	}
	sb.WriteString(": ")
	if e.Path != "" {
		sb.WriteString(e.Path)
		sb.WriteString(": ")
	}
	sb.WriteString(e.Message)
	return sb.String()
}

// Errors is every problem found while loading, in file and line order. It
// is the error type of [Load] and [Parse], so one run reports everything a
// user must fix.
type Errors []*Error

// Error lists the problems, one per line.
func (es Errors) Error() string {
	lines := make([]string, len(es))
	for i, e := range es {
		lines[i] = e.Error()
	}
	return strings.Join(lines, "\n")
}

// Unwrap returns the problems so that errors.As can find an *Error.
func (es Errors) Unwrap() []error {
	out := make([]error, len(es))
	for i, e := range es {
		out[i] = e
	}
	return out
}

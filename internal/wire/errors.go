// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package wire

import (
	"errors"
	"fmt"
)

// Errors that end a stream. Read returns them, wrapped with the line
// number where that applies, and keeps returning them on later calls.
var (
	// ErrTruncated means the stream ended after its header but without a
	// valid footer: the pass was cut off.
	ErrTruncated = errors.New("stream ended without a footer")
	// ErrNoHeader means the stream ended before a valid header.
	ErrNoHeader = errors.New("stream ended without a header")
	// ErrLineTooLong means a line exceeded Limits.MaxLineBytes.
	ErrLineTooLong = errors.New("line too long")
	// ErrStreamTooLarge means the stream exceeded Limits.MaxStreamBytes.
	ErrStreamTooLarge = errors.New("stream too large")
	// ErrUnsupportedVersion means the header names a wire version this
	// package cannot read.
	ErrUnsupportedVersion = errors.New("unsupported wire version")
)

// Problems with one line. Read reports them in a *LineError and reading
// can continue with the next line.
var (
	// ErrSyntax means a line is not a well-formed record.
	ErrSyntax = errors.New("malformed record")
	// ErrBeforeHeader means a line came before the header.
	ErrBeforeHeader = errors.New("line before the header")
	// ErrDuplicateHeader means a second header came after the first.
	ErrDuplicateHeader = errors.New("second header")
	// ErrAfterFooter means a line came after the footer.
	ErrAfterFooter = errors.New("line after the footer")
	// ErrCountMismatch means the footer's counts differ from the records
	// received.
	ErrCountMismatch = errors.New("record counts differ from the footer")
	// ErrIncompleteLine means the stream ended in the middle of a line.
	ErrIncompleteLine = errors.New("last line has no newline")
)

// LineError reports a problem with one line of a stream. The stream as a
// whole can still be read; the record on that line is lost. The message
// never contains the line's content.
type LineError struct {
	Line int
	Err  error
}

func (e *LineError) Error() string { return fmt.Sprintf("line %d: %v", e.Line, e.Err) }

// Unwrap returns the underlying error, one of the line errors above,
// possibly wrapped with detail.
func (e *LineError) Unwrap() error { return e.Err }

func lineErr(line int, err error) *LineError { return &LineError{Line: line, Err: err} }

func syntaxErr(line int, format string, args ...any) *LineError {
	return lineErr(line, fmt.Errorf("%w: "+format, append([]any{ErrSyntax}, args...)...))
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package wire

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Writer produces a valid stream: a header, records, then a footer with
// the counts of what it wrote. Tests and fakes use it to stand in for a
// discovery script. After the first error every call returns it.
type Writer struct {
	w      io.Writer
	counts Counts
	header bool
	footer bool
	err    error
}

// NewWriter returns a Writer that writes to w.
func NewWriter(w io.Writer) *Writer {
	return &Writer{w: w, counts: Counts{}}
}

// Header writes the header. It must be the first call. A zero Wire field
// means the current Version.
func (w *Writer) Header(h Header) error {
	if w.header {
		return w.fail(errors.New("header already written"))
	}
	v := h.Wire
	if v == 0 {
		v = Version
	}
	if err := checkTokens(h.ScriptVersion, h.PassID); err != nil {
		return w.fail(err)
	}
	w.header = true
	return w.line(TypeHeader, strconv.Itoa(v), h.ScriptVersion, h.PassID, formatTime(h.StartedAt))
}

// Fact writes a fact.
func (w *Writer) Fact(name string, value []byte) error {
	if err := checkTokens(name); err != nil {
		return w.fail(err)
	}
	return w.record(TypeFact, name, encode(value))
}

// Object writes one field of an object.
func (w *Writer) Object(kind, identity, field string, value []byte) error {
	if err := checkTokens(kind, field); err != nil {
		return w.fail(err)
	}
	return w.record(TypeObject, kind, encode([]byte(identity)), field, encode(value))
}

// Chunk writes one chunk of file content.
func (w *Writer) Chunk(identity string, number int, data []byte) error {
	if number < 0 || len(data) > MaxChunkBytes {
		return w.fail(fmt.Errorf("chunk %d of %d bytes is out of range", number, len(data)))
	}
	return w.record(TypeChunk, encode([]byte(identity)), strconv.Itoa(number), encode(data))
}

// Error writes an error record.
func (w *Writer) Error(kind, scope, message string) error {
	if err := checkTokens(kind); err != nil {
		return w.fail(err)
	}
	return w.record(TypeError, kind, encode([]byte(scope)), encode([]byte(message)))
}

// Footer writes the footer with the counts of every record written.
func (w *Writer) Footer(ended time.Time) error {
	if !w.header || w.footer {
		return w.fail(errors.New("footer needs a header and comes once"))
	}
	w.footer = true
	return w.line(TypeFooter, w.counts.String(), formatTime(ended))
}

// Raw writes one line as given, followed by a newline, without checks or
// counting. Tests use it to produce broken streams.
func (w *Writer) Raw(line string) error {
	if w.err != nil {
		return w.err
	}
	if _, err := io.WriteString(w.w, line+"\n"); err != nil {
		return w.fail(err)
	}
	return nil
}

func (w *Writer) record(t Type, fields ...string) error {
	if !w.header || w.footer {
		return w.fail(fmt.Errorf("%s record outside header and footer", t))
	}
	return w.line(t, fields...)
}

func (w *Writer) line(t Type, fields ...string) error {
	if w.err != nil {
		return w.err
	}
	if t != TypeFooter {
		w.counts[t]++
	}
	s := t.String() + "\t" + strings.Join(fields, "\t") + "\n"
	if _, err := io.WriteString(w.w, s); err != nil {
		return w.fail(err)
	}
	return nil
}

func (w *Writer) fail(err error) error {
	if w.err == nil {
		w.err = err
	}
	return w.err
}

func checkTokens(tokens ...string) error {
	for _, s := range tokens {
		if s == "" {
			return errors.New("empty token")
		}
		for i := 0; i < len(s); i++ {
			if s[i] <= ' ' || s[i] > '~' {
				return errors.New("token has a character outside printable ASCII")
			}
		}
	}
	return nil
}

func encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

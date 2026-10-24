// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package wire

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

// Default limits. A content chunk is 48 KiB of data, about 64 KiB once
// encoded, plus a base64 path of at most a few KiB, so 1 MiB per line
// leaves ample room. The stream limit bounds what one pass may send in
// total, phase 2 file content included.
const (
	DefaultMaxLineBytes   = 1 << 20
	DefaultMaxStreamBytes = 1 << 30
)

// Limits bounds what a Reader accepts. A zero field takes its default.
type Limits struct {
	// MaxLineBytes is the longest line accepted, newline excluded.
	MaxLineBytes int
	// MaxStreamBytes is the most bytes read from the stream in total.
	MaxStreamBytes int64
}

func (l Limits) withDefaults() Limits {
	if l.MaxLineBytes <= 0 {
		l.MaxLineBytes = DefaultMaxLineBytes
	}
	if l.MaxStreamBytes <= 0 {
		l.MaxStreamBytes = DefaultMaxStreamBytes
	}
	return l
}

// Reader reads records from a stream, one line at a time.
//
// Read returns either a record or an error, never both:
//   - io.EOF after the footer, when the stream is complete;
//   - a *LineError for a bad line (malformed, out of place, or a footer
//     whose counts disagree); the next call continues with the next line;
//   - ErrTruncated or ErrNoHeader when the stream ends early;
//   - ErrLineTooLong, ErrStreamTooLarge, ErrUnsupportedVersion or an
//     error from the underlying reader, which stop the stream.
//
// After io.EOF or an error that stops the stream, every later call returns
// the same error. A Reader is not safe for concurrent use.
type Reader struct {
	src     *bufio.Reader
	limits  Limits
	read    int64
	line    int
	header  bool
	footer  bool
	counts  Counts
	pending error
	done    error
}

// NewReader returns a Reader that reads from r within the given limits.
// It never reads more than limits.MaxStreamBytes+1 bytes from r.
func NewReader(r io.Reader, limits Limits) *Reader {
	limits = limits.withDefaults()
	return &Reader{
		src:    bufio.NewReaderSize(io.LimitReader(r, limits.MaxStreamBytes+1), limits.MaxLineBytes+1),
		limits: limits,
		counts: Counts{},
	}
}

// Received returns how many records of each type were read so far after
// the header, the header included, whether or not they were well formed.
func (r *Reader) Received() Counts {
	c := make(Counts, len(r.counts))
	for t, n := range r.counts {
		c[t] = n
	}
	return c
}

// Read returns the next record. See Reader for the errors it returns.
func (r *Reader) Read() (Record, error) {
	if r.pending != nil {
		err := r.pending
		r.pending = nil
		return nil, err
	}
	for r.done == nil {
		line, err := r.readLine()
		if err != nil {
			var le *LineError
			if errors.As(err, &le) {
				return nil, err
			}
			r.done = err
			break
		}
		rec, err := r.parse(line)
		if err != nil {
			return nil, err
		}
		if rec != nil {
			return rec, nil
		}
		// An unknown record type: skipped.
	}
	return nil, r.done
}

// readLine returns the next line without its newline. The slice is valid
// until the next call.
func (r *Reader) readLine() ([]byte, error) {
	b, err := r.src.ReadSlice('\n')
	r.read += int64(len(b))
	if len(b) > 0 || err == nil {
		r.line++
	}
	if r.read > r.limits.MaxStreamBytes {
		return nil, fmt.Errorf("line %d: %w (limit %d bytes)", r.line, ErrStreamTooLarge, r.limits.MaxStreamBytes)
	}
	switch {
	case err == nil:
		b = b[:len(b)-1]
		if len(b) > r.limits.MaxLineBytes {
			return nil, fmt.Errorf("line %d: %w (limit %d bytes)", r.line, ErrLineTooLong, r.limits.MaxLineBytes)
		}
		return b, nil
	case errors.Is(err, bufio.ErrBufferFull):
		return nil, fmt.Errorf("line %d: %w (limit %d bytes)", r.line, ErrLineTooLong, r.limits.MaxLineBytes)
	case errors.Is(err, io.EOF):
		if len(b) > 0 {
			// The next call sees a plain EOF and ends the stream.
			return nil, lineErr(r.line, ErrIncompleteLine)
		}
		return nil, r.endOfStream()
	default:
		return nil, fmt.Errorf("read stream: %w", err)
	}
}

func (r *Reader) endOfStream() error {
	switch {
	case r.footer:
		return io.EOF
	case r.header:
		return ErrTruncated
	default:
		return ErrNoHeader
	}
}

// parse turns one line into a record. It returns nil and no error for a
// record type it does not know.
func (r *Reader) parse(line []byte) (Record, error) {
	if r.footer {
		return nil, lineErr(r.line, ErrAfterFooter)
	}
	fields := bytes.Split(line, []byte{'\t'})
	if len(fields[0]) != 1 || !validType(Type(fields[0][0])) {
		if !r.header {
			return nil, lineErr(r.line, ErrBeforeHeader)
		}
		return nil, syntaxErr(r.line, "record type is not one capital letter")
	}
	t := Type(fields[0][0])
	if !r.header {
		if t != TypeHeader {
			return nil, lineErr(r.line, ErrBeforeHeader)
		}
		h, err := r.parseHeader(fields)
		if err != nil {
			return nil, err
		}
		r.header = true
		r.counts[TypeHeader]++
		return h, nil
	}
	if t != TypeFooter {
		r.counts[t]++
	}
	switch t {
	case TypeHeader:
		return nil, lineErr(r.line, ErrDuplicateHeader)
	case TypeFact:
		return r.parseFact(fields)
	case TypeObject:
		return r.parseObject(fields)
	case TypeChunk:
		return r.parseChunk(fields)
	case TypeError:
		return r.parseError(fields)
	case TypeFooter:
		return r.parseFooter(fields)
	default:
		return nil, nil
	}
}

func (r *Reader) checkFields(t Type, fields [][]byte, want int) error {
	if len(fields) != want {
		return syntaxErr(r.line, "%s record has %d fields, want %d", t, len(fields), want)
	}
	return nil
}

func (r *Reader) parseHeader(fields [][]byte) (Record, error) {
	if err := r.checkFields(TypeHeader, fields, 5); err != nil {
		return nil, err
	}
	v, err := r.number(fields[1], "wire version")
	if err != nil {
		return nil, err
	}
	if v != Version {
		r.done = fmt.Errorf("line %d: %w %d (this engine reads version %d)", r.line, ErrUnsupportedVersion, v, Version)
		return nil, r.done
	}
	script, err := r.token(fields[2], "script version")
	if err != nil {
		return nil, err
	}
	pass, err := r.token(fields[3], "pass ID")
	if err != nil {
		return nil, err
	}
	started, err := r.time(fields[4], "start time")
	if err != nil {
		return nil, err
	}
	return &Header{Line: r.line, Wire: v, ScriptVersion: script, PassID: pass, StartedAt: started}, nil
}

func (r *Reader) parseFact(fields [][]byte) (Record, error) {
	if err := r.checkFields(TypeFact, fields, 3); err != nil {
		return nil, err
	}
	name, err := r.token(fields[1], "fact name")
	if err != nil {
		return nil, err
	}
	value, err := r.base64(fields[2], "fact value")
	if err != nil {
		return nil, err
	}
	return &Fact{Line: r.line, Name: name, Value: value}, nil
}

func (r *Reader) parseObject(fields [][]byte) (Record, error) {
	if err := r.checkFields(TypeObject, fields, 5); err != nil {
		return nil, err
	}
	kind, err := r.token(fields[1], "kind")
	if err != nil {
		return nil, err
	}
	id, err := r.base64(fields[2], "identity")
	if err != nil {
		return nil, err
	}
	field, err := r.token(fields[3], "field name")
	if err != nil {
		return nil, err
	}
	value, err := r.base64(fields[4], "field value")
	if err != nil {
		return nil, err
	}
	return &Object{Line: r.line, Kind: kind, Identity: string(id), Field: field, Value: value}, nil
}

func (r *Reader) parseChunk(fields [][]byte) (Record, error) {
	if err := r.checkFields(TypeChunk, fields, 4); err != nil {
		return nil, err
	}
	id, err := r.base64(fields[1], "identity")
	if err != nil {
		return nil, err
	}
	n, err := r.number(fields[2], "chunk number")
	if err != nil {
		return nil, err
	}
	data, err := r.base64(fields[3], "chunk data")
	if err != nil {
		return nil, err
	}
	if len(data) > MaxChunkBytes {
		return nil, syntaxErr(r.line, "chunk data is %d bytes, more than %d", len(data), MaxChunkBytes)
	}
	return &Chunk{Line: r.line, Identity: string(id), Number: n, Data: data}, nil
}

func (r *Reader) parseError(fields [][]byte) (Record, error) {
	if err := r.checkFields(TypeError, fields, 4); err != nil {
		return nil, err
	}
	kind, err := r.token(fields[1], "kind")
	if err != nil {
		return nil, err
	}
	scope, err := r.base64(fields[2], "scope")
	if err != nil {
		return nil, err
	}
	msg, err := r.base64(fields[3], "message")
	if err != nil {
		return nil, err
	}
	return &ErrorRecord{Line: r.line, Kind: kind, Scope: string(scope), Message: string(msg)}, nil
}

func (r *Reader) parseFooter(fields [][]byte) (Record, error) {
	if err := r.checkFields(TypeFooter, fields, 3); err != nil {
		return nil, err
	}
	counts, err := r.parseCounts(fields[1])
	if err != nil {
		return nil, err
	}
	ended, err := r.time(fields[2], "end time")
	if err != nil {
		return nil, err
	}
	r.footer = true
	if d := counts.diff(r.counts); d != "" {
		r.pending = lineErr(r.line, fmt.Errorf("%w: %s", ErrCountMismatch, d))
	}
	return &Footer{Line: r.line, Counts: counts, EndedAt: ended}, nil
}

func (r *Reader) parseCounts(b []byte) (Counts, error) {
	c := Counts{}
	if len(b) == 0 {
		return c, nil
	}
	for _, pair := range bytes.Split(b, []byte{','}) {
		k, v, ok := bytes.Cut(pair, []byte{'='})
		if !ok || len(k) != 1 || !validType(Type(k[0])) || Type(k[0]) == TypeFooter {
			return nil, syntaxErr(r.line, "footer counts are not TYPE=N pairs")
		}
		t := Type(k[0])
		if _, dup := c[t]; dup {
			return nil, syntaxErr(r.line, "footer counts %s twice", t)
		}
		n, err := r.number(v, "footer count")
		if err != nil {
			return nil, err
		}
		c[t] = int64(n)
	}
	return c, nil
}

// token checks a plain field: printable ASCII, no spaces, not empty.
func (r *Reader) token(b []byte, what string) (string, error) {
	if len(b) == 0 {
		return "", syntaxErr(r.line, "%s is empty", what)
	}
	for _, c := range b {
		if c <= ' ' || c > '~' {
			return "", syntaxErr(r.line, "%s has a character outside printable ASCII", what)
		}
	}
	return string(b), nil
}

// number parses a decimal number without sign or leading zeros beyond a
// single "0", so each value has one spelling.
func (r *Reader) number(b []byte, what string) (int, error) {
	if len(b) == 0 || len(b) > 18 || (len(b) > 1 && b[0] == '0') {
		return 0, syntaxErr(r.line, "%s is not a decimal number", what)
	}
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, syntaxErr(r.line, "%s is not a decimal number", what)
		}
	}
	n, err := strconv.Atoi(string(b))
	if err != nil {
		return 0, syntaxErr(r.line, "%s is not a decimal number", what)
	}
	return n, nil
}

func (r *Reader) time(b []byte, what string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, string(b))
	if err != nil {
		return time.Time{}, syntaxErr(r.line, "%s is not an RFC 3339 time", what)
	}
	return t.UTC(), nil
}

// base64 decodes a free-text field. Go's decoder skips CR and LF, so the
// alphabet is checked first to keep one spelling per value.
func (r *Reader) base64(b []byte, what string) ([]byte, error) {
	for _, c := range b {
		if !isBase64Char(c) {
			return nil, syntaxErr(r.line, "%s is not valid base64", what)
		}
	}
	out := make([]byte, base64.StdEncoding.DecodedLen(len(b)))
	n, err := base64.StdEncoding.Strict().Decode(out, b)
	if err != nil {
		return nil, syntaxErr(r.line, "%s is not valid base64", what)
	}
	return out[:n], nil
}

func isBase64Char(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
		c == '+' || c == '/' || c == '='
}

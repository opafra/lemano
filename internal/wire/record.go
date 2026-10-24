// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package wire

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Version is the wire version this package reads and writes.
const Version = 1

// MaxChunkBytes is the largest amount of decoded data one content chunk
// may carry. Scripts split file content into chunks of this size.
const MaxChunkBytes = 48 << 10

// Type is a record type, one ASCII capital letter.
type Type byte

// The record types of wire version 1.
const (
	TypeHeader Type = 'H'
	TypeFact   Type = 'F'
	TypeObject Type = 'O'
	TypeChunk  Type = 'C'
	TypeError  Type = 'E'
	TypeFooter Type = 'Z'
)

// String returns the type letter.
func (t Type) String() string { return string(rune(t)) }

func validType(t Type) bool { return t >= 'A' && t <= 'Z' }

// Record is one record of a stream: a *Header, *Fact, *Object, *Chunk,
// *ErrorRecord or *Footer.
type Record interface {
	// Type returns the record type.
	Type() Type
	// LineNumber returns the line the record was read from, counting from
	// 1, or 0 for a record that was not read from a stream.
	LineNumber() int
}

// Header is the first record of a stream.
type Header struct {
	Line          int
	Wire          int
	ScriptVersion string
	PassID        string
	StartedAt     time.Time
}

// Fact is one fact about the target.
type Fact struct {
	Line  int
	Name  string
	Value []byte
}

// Object is one field of one object. An object is the set of Object
// records with the same kind and identity.
type Object struct {
	Line     int
	Kind     string
	Identity string
	Field    string
	Value    []byte
}

// Chunk is one piece of the content of a file, numbered from 0.
type Chunk struct {
	Line     int
	Identity string
	Number   int
	Data     []byte
}

// ErrorRecord reports something the script could not read: a kind, a fact
// or a path. Kind is the object kind, or "fact" for a fact.
type ErrorRecord struct {
	Line    int
	Kind    string
	Scope   string
	Message string
}

// Footer is the last record of a stream.
type Footer struct {
	Line    int
	Counts  Counts
	EndedAt time.Time
}

// Type implements Record.
func (*Header) Type() Type { return TypeHeader }

// Type implements Record.
func (*Fact) Type() Type { return TypeFact }

// Type implements Record.
func (*Object) Type() Type { return TypeObject }

// Type implements Record.
func (*Chunk) Type() Type { return TypeChunk }

// Type implements Record.
func (*ErrorRecord) Type() Type { return TypeError }

// Type implements Record.
func (*Footer) Type() Type { return TypeFooter }

// LineNumber implements Record.
func (r *Header) LineNumber() int { return r.Line }

// LineNumber implements Record.
func (r *Fact) LineNumber() int { return r.Line }

// LineNumber implements Record.
func (r *Object) LineNumber() int { return r.Line }

// LineNumber implements Record.
func (r *Chunk) LineNumber() int { return r.Line }

// LineNumber implements Record.
func (r *ErrorRecord) LineNumber() int { return r.Line }

// LineNumber implements Record.
func (r *Footer) LineNumber() int { return r.Line }

// Counts holds the number of records of each type.
type Counts map[Type]int64

// String encodes the counts as the footer does: TYPE=N pairs sorted by
// type, separated by commas.
func (c Counts) String() string {
	types := make([]Type, 0, len(c))
	for t := range c {
		types = append(types, t)
	}
	sort.Slice(types, func(i, j int) bool { return types[i] < types[j] })
	parts := make([]string, 0, len(types))
	for _, t := range types {
		parts = append(parts, t.String()+"="+strconv.FormatInt(c[t], 10))
	}
	return strings.Join(parts, ",")
}

// diff describes how got differs from want, one type at a time, or returns
// "" when they agree. A type missing from a map counts as zero.
func (c Counts) diff(got Counts) string {
	seen := make(Counts, len(c)+len(got))
	for t := range c {
		seen[t] = 0
	}
	for t := range got {
		seen[t] = 0
	}
	types := make([]Type, 0, len(seen))
	for t := range seen {
		types = append(types, t)
	}
	sort.Slice(types, func(i, j int) bool { return types[i] < types[j] })
	var parts []string
	for _, t := range types {
		if c[t] != got[t] {
			parts = append(parts, fmt.Sprintf("%s: footer says %d, received %d", t, c[t], got[t]))
		}
	}
	return strings.Join(parts, "; ")
}

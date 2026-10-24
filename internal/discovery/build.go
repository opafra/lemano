// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/opafra/lemano/internal/wire"
)

// Input is what the caller knows about a pass that the host does not
// report: the target's name, the pass ID, and what the connection learned.
type Input struct {
	// Target is the target's name.
	Target string
	// PassID is the pass the stream belongs to; the stream's header must
	// name the same pass.
	PassID string
	// Privilege is the privilege the script ran with.
	Privilege Privilege
	// HostKeySHA256 is the SHA-256 fingerprint of the host key the
	// connection verified, in OpenSSH's form ("SHA256:" and 43 base64
	// characters). It comes from the connection, never from the host.
	HostKeySHA256 string
	// EndedAt is when the stream ended. It is the document's finishedAt
	// when the stream has no footer; the zero time leaves it out.
	EndedAt time.Time
	// Limits bounds the stream; zero fields take the wire defaults.
	Limits wire.Limits
}

func (in Input) validate() error {
	switch {
	case in.Target == "":
		return errors.New("target name is empty")
	case !validPassID(in.PassID):
		return errors.New("pass ID is not valid")
	case in.Privilege != PrivilegeRoot && in.Privilege != PrivilegeUser:
		return fmt.Errorf("privilege %q is neither root nor user", in.Privilege)
	case !validFingerprint(in.HostKeySHA256):
		return errors.New("host key fingerprint is not SHA256: and 43 base64 characters")
	}
	return nil
}

func validFingerprint(s string) bool {
	b64, ok := strings.CutPrefix(s, "SHA256:")
	if !ok || len(b64) != 43 {
		return false
	}
	sum, err := base64.RawStdEncoding.Strict().DecodeString(b64)
	return err == nil && len(sum) == sha256Size
}

const sha256Size = 32

// Build reads an identity stream and returns its discovery document.
//
// A stream that is cut off, malformed in places, or reports facts it could
// not read still gives a document, with result "partial" and the problems
// in Errors. Build returns an error only when there is nothing to build
// on: invalid input, or a stream that ends or fails before its header.
//
// Build stops reading when ctx is done and records the pass as partial,
// but it cannot interrupt a Read that blocks: the caller closes r (the SSH
// session) when the pass runs out of time.
func Build(ctx context.Context, r io.Reader, in Input) (*Document, error) {
	if err := in.validate(); err != nil {
		return nil, fmt.Errorf("build discovery document: %w", err)
	}
	b := newBuilder(in)
	wr := wire.NewReader(r, in.Limits)
	for {
		if err := ctx.Err(); err != nil {
			if !b.header {
				return nil, fmt.Errorf("read identity stream: %w", err)
			}
			b.addError("wire", "stream", "stopped before the end: "+err.Error())
			break
		}
		rec, err := wr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		var le *wire.LineError
		if errors.As(err, &le) {
			b.addError("wire", "line "+strconv.Itoa(le.Line), le.Err.Error())
			continue
		}
		if err != nil {
			if !b.header {
				return nil, fmt.Errorf("read identity stream: %w", err)
			}
			if !errors.Is(err, wire.ErrTruncated) {
				// finish reports the missing footer itself.
				b.addError("wire", "stream", err.Error())
			}
			break
		}
		b.record(rec)
	}
	return b.finish(), nil
}

// builder collects one stream into a document.
type builder struct {
	in     Input
	doc    *Document
	header bool
	footer bool
	seen   map[string]bool
	os     map[string]string
}

func newBuilder(in Input) *builder {
	return &builder{
		in: in,
		doc: &Document{
			Format:    Format,
			PassID:    in.PassID,
			Target:    in.Target,
			Privilege: in.Privilege,
			Facts:     Facts{HostKeySHA256: in.HostKeySHA256},
			Objects:   []Object{},
			Errors:    []Error{},
		},
		seen: map[string]bool{},
		os:   map[string]string{},
	}
}

func (b *builder) addError(kind, scope, message string) {
	b.doc.Errors = append(b.doc.Errors, Error{Kind: kind, Scope: scope, Message: message})
}

func (b *builder) record(rec wire.Record) {
	switch r := rec.(type) {
	case *wire.Header:
		b.header = true
		b.doc.StartedAt = r.StartedAt
		b.doc.Script = Script{Wire: r.Wire, Version: r.ScriptVersion}
		if r.PassID != b.in.PassID {
			b.addError("wire", "header", "the stream names another pass")
		}
	case *wire.Fact:
		b.fact(r.Name, r.Value)
	case *wire.ErrorRecord:
		b.addError(r.Kind, r.Scope, r.Message)
	case *wire.Footer:
		b.footer = true
		t := r.EndedAt
		b.doc.FinishedAt = &t
	default:
		// The identity pass reads no objects or content; records of other
		// types belong to later scripts and are ignored here.
	}
}

// fact stores one fact. Raw machine and boot IDs are converted at once and
// their bytes wiped; no message ever includes a fact's value.
func (b *builder) fact(name string, value []byte) {
	target := name
	switch name {
	case wireMachineIDRaw:
		target = FactMachineAppID
	case wireBootIDRaw:
		target = FactBootAppID
	}
	if b.seen[target] {
		clear(value)
		b.addError("fact", target, "reported more than once")
		return
	}
	f := &b.doc.Facts
	switch name {
	case FactMachineAppID, FactBootAppID:
		id, err := parseID128(value)
		if err != nil || !id.isV4() {
			// systemd-id128 -a always yields a version 4 UUID.
			b.addError("fact", name, "not an application-specific ID")
			return
		}
		b.setID(name, id)
	case wireMachineIDRaw, wireBootIDRaw:
		id, err := convertRaw(value)
		if err != nil {
			b.addError("fact", target, "the raw ID read on the host is not a valid 128-bit ID")
			return
		}
		b.setID(target, id)
	case FactHostname, FactArch, FactKernelRunning:
		s, ok := b.text(name, value)
		if !ok {
			return
		}
		switch name {
		case FactHostname:
			f.Hostname = s
		case FactArch:
			f.Arch = s
		default:
			f.Kernel = &Kernel{Running: s}
		}
	case FactOSID, FactOSVersionID, FactOSIDLike, FactOSPrettyName:
		if !utf8.Valid(value) {
			b.addError("fact", name, "not valid UTF-8")
			return
		}
		b.os[name] = string(value)
	case FactUptimeSeconds:
		n, err := strconv.ParseInt(string(value), 10, 64)
		if err != nil || n < 0 {
			b.addError("fact", name, "not a whole number of seconds")
			return
		}
		f.UptimeSeconds = &n
	default:
		// A fact from a newer script: ignored.
		return
	}
	b.seen[target] = true
}

func (b *builder) setID(name string, id ID128) {
	if name == FactMachineAppID {
		b.doc.Facts.MachineAppID = id.String()
	} else {
		b.doc.Facts.BootAppID = id.String()
	}
}

// text checks a fact that must be non-empty UTF-8 text.
func (b *builder) text(name string, value []byte) (string, bool) {
	switch {
	case len(value) == 0:
		b.addError("fact", name, "empty")
		return "", false
	case !utf8.Valid(value):
		b.addError("fact", name, "not valid UTF-8")
		return "", false
	}
	return string(value), true
}

// requiredFacts are the facts the identity script always reports, as a
// value or as an error.
func requiredFacts() []string {
	return []string{
		FactMachineAppID, FactHostname,
		FactOSID, FactOSVersionID, FactOSIDLike, FactOSPrettyName,
		FactArch, FactKernelRunning, FactBootAppID, FactUptimeSeconds,
	}
}

func (b *builder) finish() *Document {
	d := b.doc
	if len(b.os) > 0 {
		// os-release's documented defaults for keys that are not set.
		o := &OS{
			ID:         b.os[FactOSID],
			IDLike:     strings.Fields(b.os[FactOSIDLike]),
			VersionID:  b.os[FactOSVersionID],
			PrettyName: b.os[FactOSPrettyName],
		}
		if o.ID == "" {
			o.ID = "linux"
		}
		if o.PrettyName == "" {
			o.PrettyName = "Linux"
		}
		if o.IDLike == nil {
			o.IDLike = []string{}
		}
		d.Facts.OS = o
		d.Facts.Family = FamilyOf(o.ID, o.IDLike)
	} else {
		d.Facts.Family = FamilyUnknown
	}

	reported := map[string]bool{}
	for _, e := range d.Errors {
		if e.Kind == "fact" {
			reported[e.Scope] = true
		}
	}
	for _, name := range requiredFacts() {
		if !b.seen[name] && !reported[name] {
			b.addError("fact", name, "not reported")
		}
	}

	if !b.footer {
		b.addError("wire", "stream", wire.ErrTruncated.Error())
		if !b.in.EndedAt.IsZero() {
			t := b.in.EndedAt.UTC()
			d.FinishedAt = &t
		}
	}
	d.Result = ResultComplete
	if len(d.Errors) > 0 {
		d.Result = ResultPartial
	}
	return d
}

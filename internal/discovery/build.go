// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/wire"
)

// Input is what the caller knows about a pass that the host does not
// report: the target's name, the pass ID, what the connection learned,
// and which kinds the script ran.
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
	// Kinds types and checks the objects in the stream. Objects of a kind
	// not in it are refused.
	Kinds *kinds.Set
	// Ran lists the kinds the script ran, in order. They make the
	// document's coverage; none leaves it out.
	Ran []string
	// GapsExpected says the target runs without root on purpose and the
	// script ran as the login user. An error the host reports for a fact
	// or a kind that ran, with a message that reports a privilege gap
	// (see PermissionDenied), is then expected: it is kept in Errors,
	// marked Expected, and does not make the document partial.
	GapsExpected bool
	// Accept lists the gaps the target accepts (see Accept): errors they
	// cover are kept in Errors, marked Accepted, and do not make the
	// document partial.
	Accept []Accept
	// Seal turns a sensitive value into the keyed hash kept in its place:
	// the sensitive fields of each kind (Kind.Sensitive) and the settings
	// of ssh.effective that hold a command or free text. The document
	// never holds those values in plain text. Required.
	Seal kinds.Seal
	// Keep, when set, receives the text of each sensitive field a kind
	// keeps (Kind.Kept) with the keyed hash that stands in its place, to
	// store it encrypted. An error is reported as an error of the pass.
	Keep func(ctx context.Context, sealed string, text []byte) error
	// KeepData names the C records a step prints for the next pass (the
	// Checkout kind's checkout-files): their data is kept in the
	// document's Data, in order. Other C records are ignored.
	KeepData []string
}

func (in Input) validate() error {
	switch {
	case in.Seal == nil:
		return errors.New("no seal for sensitive values")
	case in.Target == "":
		return errors.New("target name is empty")
	case !validPassID(in.PassID):
		return errors.New("pass ID is not valid")
	case in.Privilege != PrivilegeRoot && in.Privilege != PrivilegeUser:
		return fmt.Errorf("privilege %q is neither root nor user", in.Privilege)
	case !validFingerprint(in.HostKeySHA256):
		return errors.New("host key fingerprint is not SHA256: and 43 base64 characters")
	}
	for _, k := range in.Ran {
		if in.Kinds == nil {
			return errors.New("kinds ran but no kind set was given")
		}
		if _, ok := in.Kinds.Get(k); !ok {
			return fmt.Errorf("kind %s ran but is not in the kind set", k)
		}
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

// Build reads an inventory stream and returns its discovery document.
//
// A stream that is cut off, malformed in places, or reports facts or
// kinds it could not read still gives a document, with result "partial"
// and the problems in Errors; with Input.GapsExpected, privilege gaps
// alone leave it complete. Build returns an error only when there is
// nothing to build on: invalid input, or a stream that ends or fails
// before its header.
//
// Build stops reading when ctx is done and records the pass as partial,
// but it cannot interrupt a Read that blocks: the caller closes r (the SSH
// session) when the pass runs out of time.
func Build(ctx context.Context, r io.Reader, in Input) (*Document, error) {
	if err := in.validate(); err != nil {
		return nil, fmt.Errorf("build discovery document: %w", err)
	}
	b := newBuilder(in)
	b.ctx = ctx
	wr := wire.NewReader(r, in.Limits)
	for {
		if err := ctx.Err(); err != nil {
			if !b.header {
				return nil, fmt.Errorf("read inventory stream: %w", err)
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
				return nil, fmt.Errorf("read inventory stream: %w", err)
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

// MaxObjects bounds the objects one stream may report; a host with more
// resources than this is not something a pass can hold in memory safely.
const MaxObjects = 1_000_000

// objectKey identifies an object in a stream.
type objectKey struct{ kind, id string }

// builder collects one stream into a document.
type builder struct {
	// ctx is the context of Build, for what a keep function stores.
	ctx       context.Context //nolint:containedctx // the builder lives for one Build call
	in        Input
	doc       *Document
	header    bool
	footer    bool
	seen      map[string]bool
	os        map[string]string
	installed []string
	objects   map[objectKey][]kinds.Field
	order     []objectKey
	tooMany   bool
	// dataNext is the number of the next chunk of each kept name; -1
	// once one came out of order.
	dataNext map[string]int
	// unsupported holds the kinds that said they are not supported on the
	// host.
	unsupported map[string]bool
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
		seen:        map[string]bool{},
		os:          map[string]string{},
		objects:     map[objectKey][]kinds.Field{},
		unsupported: map[string]bool{},
	}
}

func (b *builder) addError(kind, scope, message string) {
	e := Error{Kind: kind, Scope: scope, Message: message}
	Classify(&e, b.in.Accept)
	b.doc.Errors = append(b.doc.Errors, e)
}

// expectedGap reports whether an error the host reported is a privilege
// gap the target expects: only for facts and the kinds the script ran, so
// a problem with the stream or the script itself always counts.
func (b *builder) expectedGap(kind, message string) bool {
	if !b.in.GapsExpected || !PermissionDenied(message) {
		return false
	}
	return kind == FactsKind || slices.Contains(b.in.Ran, kind)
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
	case *wire.Object:
		key := objectKey{r.Kind, r.Identity}
		fields, ok := b.objects[key]
		if !ok {
			if len(b.order) >= MaxObjects {
				if !b.tooMany {
					b.tooMany = true
					b.addError("wire", "stream", "more than "+strconv.Itoa(MaxObjects)+" objects; the rest is ignored")
				}
				return
			}
			b.order = append(b.order, key)
		}
		b.objects[key] = append(fields, kinds.Field{Name: r.Field, Value: r.Value})
	case *wire.ErrorRecord:
		if Unsupported(r.Scope, r.Message) && slices.Contains(b.in.Ran, r.Kind) {
			// A kind's statement about itself, not an error of the pass.
			b.unsupported[r.Kind] = true
			return
		}
		b.addError(r.Kind, r.Scope, r.Message)
		if b.expectedGap(r.Kind, r.Message) {
			last := &b.doc.Errors[len(b.doc.Errors)-1]
			last.Expected, last.Accepted = true, false
		}
	case *wire.Footer:
		b.footer = true
		t := r.EndedAt
		b.doc.FinishedAt = &t
	case *wire.Chunk:
		// Data a step keeps for the next pass, in numbered chunks; any
		// other chunk belongs to the content script, read by ReadContent.
		if !slices.Contains(b.in.KeepData, r.Identity) {
			return
		}
		if b.doc.Data == nil {
			b.doc.Data = map[string][]byte{}
			b.dataNext = map[string]int{}
		}
		if r.Number != b.dataNext[r.Identity] {
			// Out of order: not kept at all, so the step starts afresh
			// next time. A cache, not an observation: no error.
			b.dataNext[r.Identity] = -1
			delete(b.doc.Data, r.Identity)
			return
		}
		b.dataNext[r.Identity]++
		b.doc.Data[r.Identity] = append(b.doc.Data[r.Identity], r.Data...)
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
	case FactSSHEffective:
		if !utf8.Valid(value) {
			b.addError("fact", name, "not valid UTF-8")
			return
		}
		eff := map[string][]string{}
		for _, line := range strings.Split(string(value), "\n") {
			key, val, ok := strings.Cut(line, " ")
			if !ok || key == "" {
				continue
			}
			eff[key] = append(eff[key], sealSSHSetting(key, val, b.in.Seal))
		}
		// The values just sealed are not kept in plain text.
		clear(value)
		if len(eff) == 0 {
			b.addError("fact", name, "no setting reported")
			return
		}
		b.ssh().Effective = eff
	case FactHostname, FactArch, FactKernelRunning, FactVirtualization, FactSSHPermitRootLogin:
		s, ok := b.text(name, value)
		if !ok {
			return
		}
		switch name {
		case FactHostname:
			f.Hostname = s
		case FactArch:
			f.Arch = s
		case FactVirtualization:
			f.Virtualization = s
		case FactSSHPermitRootLogin:
			b.ssh().PermitRootLogin = s
		default:
			f.Kernel = &Kernel{Running: s}
		}
	case FactKernelInstalled:
		if !utf8.Valid(value) {
			b.addError("fact", name, "not valid UTF-8")
			return
		}
		list := strings.Fields(string(value))
		slices.Sort(list)
		b.installed = slices.Compact(list)
	case FactOSID, FactOSVersionID, FactOSIDLike, FactOSPrettyName, FactOSVersionCodename:
		if !utf8.Valid(value) {
			b.addError("fact", name, "not valid UTF-8")
			return
		}
		b.os[name] = string(value)
	case FactLoadAverage:
		var la []float64
		for _, w := range strings.Fields(string(value)) {
			v, err := strconv.ParseFloat(w, 64)
			if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
				la = nil
				break
			}
			la = append(la, v)
		}
		if len(la) != 3 {
			b.addError("fact", name, "not three load averages")
			return
		}
		f.LoadAverage = la
	case FactUptimeSeconds, FactCPUs, FactCPULimit, FactMemoryBytes:
		n, err := strconv.ParseInt(string(value), 10, 64)
		if err != nil || n < 0 {
			b.addError("fact", name, "not a whole number")
			return
		}
		switch name {
		case FactUptimeSeconds:
			f.UptimeSeconds = &n
		case FactCPUs:
			f.CPUs = &n
		case FactCPULimit:
			if n < 1 {
				b.addError("fact", name, "not a whole number of processors")
				return
			}
			f.CPULimit = &n
		default:
			f.MemoryBytes = &n
		}
	case FactUpdatesPending, FactUpdatesSecurity:
		if reason := string(value); reason == ReasonNeedsDnf || reason == ReasonNoDnfCache {
			if f.Updates == nil {
				f.Updates = &Updates{}
			}
			if f.Updates.Unavailable == nil {
				f.Updates.Unavailable = map[string]string{}
			}
			f.Updates.Unavailable[strings.TrimPrefix(name, "updates.")] = reason
		} else if string(value) != unknownValue {
			n, err := strconv.ParseInt(string(value), 10, 64)
			if err != nil || n < 0 {
				b.addError("fact", name, "not a whole number")
				return
			}
			if f.Updates == nil {
				f.Updates = &Updates{}
			}
			if name == FactUpdatesPending {
				f.Updates.Pending = &n
			} else {
				f.Updates.Security = &n
			}
		}
	case FactFirstBoot:
		n, err := strconv.ParseInt(string(value), 10, 64)
		if err != nil || n <= 0 {
			b.addError("fact", name, "not a time in seconds")
			return
		}
		b.firstBoot().Time = n
	case FactFirstBootSource:
		switch s := string(value); s {
		case FirstBootMachineID, FirstBootCloudInit, FirstBootInstaller:
			b.firstBoot().Source = s
		default:
			b.addError("fact", name, "not a known source")
		}
	case FactContainers:
		parts := strings.Split(string(value), "\t")
		if len(parts) != 7 {
			b.addError("fact", name, "not a container summary")
			return
		}
		c := &Containers{Engine: parts[0], Cluster: parts[2] == "1"}
		var e1, e2, e3 error
		c.Running, e1 = strconv.Atoi(parts[1])
		c.Volumes, e2 = strconv.Atoi(parts[3])
		c.Networks, e3 = strconv.Atoi(parts[4])
		if e1 != nil || e2 != nil || e3 != nil || c.Engine == "" {
			b.addError("fact", name, "not a container summary")
			return
		}
		for _, im := range strings.Split(parts[5], ",") {
			if im == "" {
				continue
			}
			if len(c.Images) < 10 {
				c.Images = append(c.Images, im)
			} else {
				c.MoreImages++
			}
		}
		for _, g := range strings.Split(parts[6], ",") {
			if g != "" {
				c.Groups = append(c.Groups, g)
			}
		}
		f.Containers = c
	case FactUnfinishedTrials, FactFailedUndos:
		var ids []string
		for _, id := range strings.Fields(string(value)) {
			if len(id) < 8 || len(id) > 32 || strings.ContainsFunc(id, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
				b.addError("fact", name, "not a list of trial IDs")
				return
			}
			ids = append(ids, id)
		}
		slices.Sort(ids)
		if name == FactFailedUndos {
			f.FailedUndos = ids
		} else {
			f.UnfinishedTrials = ids
		}
	case FactRebootRequired:
		switch string(value) {
		case "true", "false":
			v := string(value) == "true"
			f.RebootRequired = &v
		case unknownValue:
		default:
			b.addError("fact", name, "not true, false or unknown")
			return
		}
	default:
		// A fact from a newer script: ignored.
		return
	}
	b.seen[target] = true
}

// ssh returns the document's ssh facts, created when first needed.
func (b *builder) ssh() *SSH {
	if b.doc.Facts.SSH == nil {
		b.doc.Facts.SSH = &SSH{}
	}
	return b.doc.Facts.SSH
}

func (b *builder) firstBoot() *FirstBoot {
	if b.doc.Facts.FirstBoot == nil {
		b.doc.Facts.FirstBoot = &FirstBoot{}
	}
	return b.doc.Facts.FirstBoot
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

// requiredFacts are the facts the facts step always reports, as a value
// or as an error.
func requiredFacts() []string {
	return []string{
		FactMachineAppID, FactHostname,
		FactOSID, FactOSVersionID, FactOSIDLike, FactOSPrettyName,
		FactArch, FactKernelRunning, FactKernelInstalled, FactBootAppID, FactUptimeSeconds,
		FactRebootRequired, FactUpdatesPending, FactUpdatesSecurity,
		FactVirtualization, FactCPUs, FactMemoryBytes, FactSSHPermitRootLogin, FactSSHEffective,
	}
}

func (b *builder) finish() *Document {
	d := b.doc
	if fb := d.Facts.FirstBoot; fb != nil && (fb.Time == 0 || fb.Source == "") {
		// A time without its source, or a source without its time, says
		// nothing.
		d.Facts.FirstBoot = nil
	}
	if len(b.os) > 0 {
		// os-release's documented defaults for keys that are not set.
		o := &OS{
			ID:              b.os[FactOSID],
			IDLike:          strings.Fields(b.os[FactOSIDLike]),
			VersionID:       b.os[FactOSVersionID],
			VersionCodename: b.os[FactOSVersionCodename],
			PrettyName:      b.os[FactOSPrettyName],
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
	if d.Facts.Kernel != nil && len(b.installed) > 0 {
		d.Facts.Kernel.Installed = b.installed
	}

	reported := map[string]bool{}
	for _, e := range d.Errors {
		if e.Kind == FactsKind {
			reported[e.Scope] = true
		}
	}
	for _, name := range requiredFacts() {
		if !b.seen[name] && !reported[name] {
			b.addError(FactsKind, name, "not reported")
		}
	}

	b.objectsAndCoverage()

	if !b.footer {
		b.addError("wire", "stream", wire.ErrTruncated.Error())
		if !b.in.EndedAt.IsZero() {
			t := b.in.EndedAt.UTC()
			d.FinishedAt = &t
		}
	}
	d.Result = ResultComplete
	if Unexpected(d.Errors) > 0 {
		d.Result = ResultPartial
	}
	return d
}

// Unexpected counts the errors that are neither expected privilege gaps
// nor accepted.
func Unexpected(errs []Error) int {
	n := 0
	for _, e := range errs {
		if !e.Expected && !e.Accepted {
			n++
		}
	}
	return n
}

// objectsAndCoverage types and checks each object against its kind, and
// decides which kinds were read, which failed and which were skipped by
// design. A kind failed when its step stopped (an error with an empty
// scope), when it reported errors and no object, or when one of its
// objects does not match its schema. An error about one path or identity
// alone leaves the kind read. Expected privilege gaps never fail a kind:
// a kind whose only problems are such gaps is read when it printed
// objects, and skipped (it needs root) when it printed none. A kind that
// said it is not supported on the host (see Unsupported) is neither read
// nor failed: it is listed as unsupported, whatever the privilege.
func (b *builder) objectsAndCoverage() {
	d := b.doc
	bad := map[string]bool{}
	count := map[string]int{}
	keyedSeen := map[objectKey]bool{}
	for _, key := range b.order {
		var k *kinds.Kind
		if b.in.Kinds != nil {
			k, _ = b.in.Kinds.Get(key.kind)
		}
		switch {
		case k == nil:
			b.addError(key.kind, "", "objects of a kind this engine does not know")
			continue
		case !slices.Contains(b.in.Ran, key.kind):
			b.addError(key.kind, "", "objects of a kind the script did not run")
			continue
		case key.id == "":
			b.addError(key.kind, "", "an object without a valid identity")
			bad[key.kind] = true
			continue
		case !utf8.ValidString(key.id):
			// A name in another encoding (a Latin-1 file name) is a
			// problem with that object alone: it is left out and named
			// with its bytes escaped, and the kind is still read.
			b.addError(key.kind, strconv.QuoteToASCII(key.id), "identity is not valid UTF-8: object not read")
			continue
		}
		// A keyed identity is replaced before anything names the object,
		// errors included.
		id, ok := k.KeyIdentity(key.id, b.in.Seal)
		if !ok {
			b.addError(key.kind, "", "an object whose identity does not end in the SHA-256 the kind declares")
			bad[key.kind] = true
			continue
		}
		if id != key.id {
			if keyedSeen[objectKey{key.kind, id}] {
				b.addError(key.kind, id, "two objects have the same keyed identity")
				bad[key.kind] = true
				continue
			}
			keyedSeen[objectKey{key.kind, id}] = true
		}
		status, err := k.DecodeStatus(b.objects[key])
		if err == nil {
			err = k.ValidateStatus(status)
		}
		if err != nil {
			b.addError(key.kind, id, err.Error())
			if !errors.Is(err, kinds.ErrNotUTF8) {
				bad[key.kind] = true
			}
			continue
		}
		var keep kinds.Keep
		if b.in.Keep != nil {
			keep = func(sealed string, text []byte) error { return b.in.Keep(b.ctx, sealed, text) }
		}
		if err := k.SealSensitive(status, b.in.Seal, keep); err != nil {
			b.addError(key.kind, id, "could not keep the text of a sensitive field: "+err.Error())
		}
		count[key.kind]++
		d.Objects = append(d.Objects, Object{Kind: key.kind, ID: id, Status: status})
	}
	b.objects = nil
	if len(b.in.Ran) == 0 {
		return
	}
	stopped := map[string]bool{}
	reported := map[string]bool{}
	gaps := map[string]bool{}
	for _, e := range d.Errors {
		if e.Expected {
			gaps[e.Kind] = true
			continue
		}
		if e.Accepted {
			continue
		}
		reported[e.Kind] = true
		if e.Scope == "" {
			stopped[e.Kind] = true
		}
	}
	cov := &Coverage{KindsRead: []string{}, KindsFailed: []string{}}
	for _, kind := range b.in.Ran {
		switch {
		case b.unsupported[kind] && (bad[kind] || reported[kind] || count[kind] > 0):
			// A kind that is not supported has nothing to read and nothing
			// to fail at: objects or other errors beside the statement
			// mean the step is wrong.
			b.addError(kind, "", "reported itself not supported on this host and also objects or errors")
			cov.KindsFailed = append(cov.KindsFailed, kind)
		case b.unsupported[kind]:
			cov.KindsUnsupported = append(cov.KindsUnsupported, kind)
		case bad[kind] || stopped[kind] || (reported[kind] && count[kind] == 0):
			cov.KindsFailed = append(cov.KindsFailed, kind)
		case gaps[kind] && count[kind] == 0:
			cov.KindsSkipped = append(cov.KindsSkipped, kind)
		default:
			cov.KindsRead = append(cov.KindsRead, kind)
		}
	}
	d.Coverage = cov
}

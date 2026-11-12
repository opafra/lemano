// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/opafra/lemano/internal/canonical"
)

// Format is the version of the generation record format.
const Format = 1

// Generation is the engine's record of one target at one moment. It is
// stored as its canonical JSON (RFC 8785), and its hash covers every
// field except Hash and Signatures, Parent's hash included, so that each
// generation vouches for the whole history before it.
type Generation struct {
	// Format is the record format, always Format.
	Format int `json:"format"`
	// Target is the target's name.
	Target string `json:"target"`
	// TargetUID says which life of the target the generation belongs to:
	// a UUID set at the target's first discovery and replaced when a new
	// machine identity is confirmed. Generations before and after a
	// reinstall share the name and the chain but not the UID.
	TargetUID string `json:"targetUid"`
	// Seq numbers the target's generations from 0, by one.
	Seq int64 `json:"seq"`
	// Parent is the previous generation; nil for generation 0.
	Parent *Parent `json:"parent,omitempty"`
	// CreatedAt is when the generation was written, in UTC.
	CreatedAt time.Time `json:"createdAt"`
	// Engine names the engine that wrote it.
	Engine Engine `json:"engine"`
	// Trigger says what wrote it.
	Trigger Trigger `json:"trigger"`
	// Status is complete, partial or failed.
	Status Status `json:"status"`
	// Observation is the discovery pass behind the observed side.
	Observation *Observation `json:"observation,omitempty"`
	// Desired is the declared side of a generation; it is nil when
	// the generation has only an observed side.
	Desired *Desired `json:"desired,omitempty"`
	// Objects maps each resource's identity ("Kind/identity") to the hash
	// of its object record.
	Objects map[string]canonical.Digest `json:"objects"`
	// Source is the earlier generation a revert or a trial put back:
	// its number and its hash. Left out for other triggers.
	Source *Parent `json:"source,omitempty"`
	// Trial describes the trial a generation of trigger trial records:
	// the one started, or its outcome. Left out for other triggers.
	Trial *Trial `json:"trial,omitempty"`
	// Approval says how a revert was approved, or a trial confirmed: one
	// of the Approval values. Left out for other generations.
	Approval string `json:"approval,omitempty"`
	// Changes lists the changes an apply, revert or trial attempted.
	Changes []Change `json:"changes"`
	// Attribution records what is known about changes the engine did not
	// make. Its entries are kept as given.
	Attribution []json.RawMessage `json:"attribution"`
	// Hash is the SHA-256 of the canonical generation without Hash and
	// Signatures.
	Hash canonical.Digest `json:"hash"`
	// Signatures holds signature envelopes over the generation. None are
	// written yet; the field exists so that adding them needs no new
	// format.
	Signatures []json.RawMessage `json:"signatures"`
}

// Parent names the previous generation of the same target.
type Parent struct {
	Seq  int64            `json:"seq"`
	Hash canonical.Digest `json:"hash"`
}

// Engine identifies the engine that wrote a generation.
type Engine struct {
	Version string `json:"version"`
}

// Trigger says what wrote a generation, for which run, who, and through
// what.
type Trigger struct {
	Type  TriggerType `json:"type"`
	Run   string      `json:"run,omitempty"`
	Actor *Actor      `json:"actor,omitempty"`
	Via   string      `json:"via,omitempty"`
	// Outside describes the run of another tool a generation of trigger
	// run records; left out for other triggers.
	Outside *OutsideRun `json:"outside,omitempty"`
}

// OutsideRun is a run of another tool, as the tool described it. Lemano
// keeps its fields as given and never interprets them.
type OutsideRun struct {
	Tool  string            `json:"tool"`
	ID    string            `json:"id"`
	Title string            `json:"title,omitempty"`
	Unit  string            `json:"unit,omitempty"`
	Meta  map[string]string `json:"meta,omitempty"`
	// Outcome is how the run ended on this host (ok, failed, unreachable);
	// empty when the tool did not say.
	Outcome string `json:"outcome,omitempty"`
}

// Actor is who caused a generation to be written.
type Actor struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// TriggerType is the operation that wrote a generation.
type TriggerType string

// Trigger types.
const (
	TriggerDiscover TriggerType = "discover"
	TriggerImport   TriggerType = "import"
	TriggerApply    TriggerType = "apply"
	TriggerRevert   TriggerType = "revert"
	TriggerTrial    TriggerType = "trial"
	// TriggerRun: a pass read right after a run of another tool, which
	// the generation describes in Trigger.Outside.
	TriggerRun TriggerType = "run"
)

func (t TriggerType) valid() bool {
	switch t {
	case TriggerDiscover, TriggerImport, TriggerApply, TriggerRevert, TriggerTrial, TriggerRun:
		return true
	}
	return false
}

// Status says whether what the generation records completed.
type Status string

// Statuses.
const (
	StatusComplete Status = "complete"
	StatusPartial  Status = "partial"
	StatusFailed   Status = "failed"
)

func (s Status) valid() bool {
	return s == StatusComplete || s == StatusPartial || s == StatusFailed
}

// Observation describes the discovery pass that produced the observed
// side of a generation.
type Observation struct {
	PassID      string    `json:"passId"`
	StartedAt   time.Time `json:"startedAt"`
	FinishedAt  time.Time `json:"finishedAt"`
	KindsRead   []string  `json:"kindsRead"`
	KindsFailed []string  `json:"kindsFailed"`
	// KindsSkipped are the kinds skipped because they need root,
	// on a target that runs without root on purpose; their objects
	// are absent. Left out when there are none, so a generation of
	// a target read as root has no such field.
	KindsSkipped []string `json:"kindsSkipped,omitempty"`
	// KindsUnsupported are the kinds that cannot apply on the host at all;
	// their objects are absent. Left out when there are none, like
	// KindsSkipped, so a generation of a host every kind supports is
	// unchanged.
	KindsUnsupported []string `json:"kindsUnsupported,omitempty"`
	// NotRead lists the files or directories a kind that was read could
	// not read for lack of privilege, with the objects the generation
	// keeps from an earlier one for each. Left out when there are none,
	// so a generation that read everything is unchanged.
	NotRead []NotRead `json:"notRead,omitempty"`
	// FirstPackageCheck lists what the target's first full check of its
	// package files found: the starting point, not changes. Set only on
	// the generation that check wrote, and left out otherwise, so other
	// generations are unchanged.
	FirstPackageCheck *FirstPackageCheck `json:"firstPackageCheck,omitempty"`
	// Facts are the target's facts as the engine records them. The store
	// keeps them as given, in canonical form.
	Facts json.RawMessage `json:"facts"`
}

// FirstPackageCheck is what a target's first full package check found:
// File objects only that check could see as they are, each with the
// record the generation holds for it. While an object keeps that record,
// comparisons do not count it as added or changed.
type FirstPackageCheck struct {
	// Differ are the package files that differ from their package's copy;
	// Missing those a package installed that are gone.
	Differ  []PackageFinding `json:"differ,omitempty"`
	Missing []PackageFinding `json:"missing,omitempty"`
}

// PackageFinding is one object a first package check found.
type PackageFinding struct {
	// Object is the object's key, "File/<path>".
	Object string `json:"object"`
	// Record is the hash of its record in the generation.
	Record canonical.Digest `json:"record"`
}

// NotRead is a file or a directory that a kind could not read in a pass,
// and the objects read from it before, kept unchanged.
type NotRead struct {
	Kind string `json:"kind"`
	// Source is the absolute path that could not be read.
	Source string `json:"source"`
	// PassID is the first pass that could not read it.
	PassID string `json:"passId"`
	// Kept says what is kept of each object: nothing is said for the
	// whole object, which the pass did not see at all, and KeptContent
	// for a file the pass could list but not read, whose record is the
	// pass's own with the content fields of the earlier one.
	Kept string `json:"kept,omitempty"`
	// Objects are the identities ("Kind/identity") of the objects kept,
	// sorted.
	Objects []string `json:"objects"`
}

// KeptContent is the Kept value of a file that was listed and not read.
const KeptContent = "content"

// KeptPackageCheck is the Kept value of a package file whose check
// against its package did not finish in the pass: whether it differs
// from its package is the earlier record's (the whole earlier record
// when the pass did not list the file).
const KeptPackageCheck = "packageCheck"

// Desired is the declared side of a generation.
type Desired struct {
	Specs       []SpecRef        `json:"specs"`
	ObjectsHash canonical.Digest `json:"objectsHash"`
}

// SpecRef names one revision of a spec.
type SpecRef struct {
	Name        string           `json:"name"`
	Revision    int64            `json:"revision"`
	ContentHash canonical.Digest `json:"contentHash"`
}

// Change is one change an apply, revert or trial attempted: the object
// it is for ("Kind/identity"), its operation (create, update, delete or
// reaction:<name>) and its result. Reason says why a change was skipped
// or failed; it never holds a value or a file's content.
type Change struct {
	ID     string `json:"id"`
	Op     string `json:"op"`
	Result string `json:"result"`
	Reason string `json:"reason,omitempty"`
}

// The results of a change.
const (
	ChangeApplied = "applied"
	ChangeSkipped = "skipped"
	ChangeFailed  = "failed"
	// ChangeUnknown: the host did not say, for example because the
	// connection was cut.
	ChangeUnknown = "unknown"
)

func validChangeResult(r string) bool {
	switch r {
	case ChangeApplied, ChangeSkipped, ChangeFailed, ChangeUnknown:
		return true
	}
	return false
}

// Trial is a change on the host that undoes itself when its window ends
// unless it is confirmed. The generation that starts one has the outcome
// TrialPending; the generation that records what became of it has the
// same ID and another outcome.
type Trial struct {
	// ID names the trial on the host.
	ID string `json:"id"`
	// Window is how long the host waits before undoing, in seconds.
	Window int64 `json:"window"`
	// ExpiresAt is when the window ends, by the engine's clock.
	ExpiresAt time.Time `json:"expiresAt"`
	// Outcome is one of the trial outcomes.
	Outcome string `json:"outcome"`
}

// The outcomes of a trial.
const (
	// TrialPending: the window is open; the host undoes the change when
	// it ends unless it is confirmed.
	TrialPending = "pending"
	// TrialConfirmed: confirmed after a fresh login; the host keeps the
	// change.
	TrialConfirmed = "confirmed"
	// TrialReverted: not confirmed, and a later pass found every change
	// undone by the host.
	TrialReverted = "reverted"
	// TrialPartlyReverted: a later pass found some changes undone and
	// others not.
	TrialPartlyReverted = "partlyReverted"
	// TrialNotReverted: not confirmed, and a later pass found no change
	// undone: the host lost its timer (a reboot during the window) or
	// could not undo.
	TrialNotReverted = "notReverted"
	// TrialUndone: not kept, and undone at once by Lemano on the host.
	TrialUndone = "undone"
)

func validTrialOutcome(o string) bool {
	switch o {
	case TrialPending, TrialConfirmed, TrialReverted, TrialPartlyReverted, TrialNotReverted, TrialUndone:
		return true
	}
	return false
}

// How a revert was approved, or a trial confirmed.
const (
	// ApprovalTyped: someone typed yes at the terminal.
	ApprovalTyped = "typed"
	// ApprovalAutoApprove: the command was run with --auto-approve.
	ApprovalAutoApprove = "auto-approve"
	// ApprovalAutoConfirm: the trial was kept with --auto-confirm, once
	// the fresh login worked.
	ApprovalAutoConfirm = "auto-confirm"
	// ApprovalExpectPlan: the command was given the digest of a plan that
	// was shown, and the plan it built had that digest.
	ApprovalExpectPlan = "expect-plan"
)

func validApproval(a string) bool {
	switch a {
	case "", ApprovalTyped, ApprovalAutoApprove, ApprovalAutoConfirm, ApprovalExpectPlan:
		return true
	}
	return false
}

// Fields left out of the generation hash.
var unhashedFields = []string{"hash", "signatures"}

// generationHash computes the hash of a generation document: the SHA-256
// of the canonical form of every member except hash and signatures. It
// works on the JSON members, not on the Go type, so that a member this
// version does not know is covered too.
func generationHash(doc []byte) (canonical.Digest, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(doc, &members); err != nil {
		return canonical.Digest{}, fmt.Errorf("%w: not a JSON object", ErrCorrupt)
	}
	for _, f := range unhashedFields {
		delete(members, f)
	}
	b, err := canonical.Marshal(members)
	if err != nil {
		return canonical.Digest{}, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	return canonical.Sum(b), nil
}

// sealGeneration fills in the hash of g and returns its canonical
// document.
func sealGeneration(g *Generation) ([]byte, error) {
	g.Hash = canonical.Digest{}
	unsealed, err := canonical.Marshal(g)
	if err != nil {
		return nil, fmt.Errorf("%w: encode generation: %w", ErrInvalid, err)
	}
	h, err := generationHash(unsealed)
	if err != nil {
		return nil, err
	}
	g.Hash = h
	doc, err := canonical.Marshal(g)
	if err != nil {
		return nil, fmt.Errorf("%w: encode generation: %w", ErrInvalid, err)
	}
	return doc, nil
}

// decodeGeneration parses a stored generation document and checks that it
// is exactly what this package writes: canonical JSON, format 1, every
// member known, and a hash that matches its content.
func decodeGeneration(doc []byte) (Generation, error) {
	var g Generation
	if err := checkCanonical(doc); err != nil {
		return g, err
	}
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&g); err != nil {
		return Generation{}, fmt.Errorf("%w: generation: %w", ErrCorrupt, err)
	}
	if g.Format != Format {
		return Generation{}, fmt.Errorf("%w: generation format %d, want %d", ErrCorrupt, g.Format, Format)
	}
	// Encoding the decoded value again must give the same bytes: a
	// document with a member spelled another way (an empty field this
	// package omits, a time with trailing zeros) was not written here.
	again, err := canonical.Marshal(g)
	if err != nil || !bytes.Equal(again, doc) {
		return Generation{}, fmt.Errorf("%w: generation is not in the form this package writes", ErrCorrupt)
	}
	h, err := generationHash(doc)
	if err != nil {
		return Generation{}, err
	}
	if h != g.Hash {
		return Generation{}, fmt.Errorf("%w: generation %d of %s does not match its hash", ErrCorrupt, g.Seq, g.Target)
	}
	return g, nil
}

// checkCanonical fails unless doc is already in canonical form, which is
// how every record is written. A stored record that is not canonical was
// changed outside this package.
func checkCanonical(doc []byte) error {
	c, err := canonical.Transform(doc)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if !bytes.Equal(c, doc) {
		return fmt.Errorf("%w: not in canonical form", ErrCorrupt)
	}
	return nil
}

// validUID reports whether s is a UUID written in its canonical form:
// lowercase hexadecimal in groups of 8, 4, 4, 4 and 12.
func validUID(s string) bool {
	u, err := uuid.Parse(s)
	return err == nil && u.String() == s
}

// prepare checks what the caller filled in and sets the fields the store
// owns, except seq, parent and hash, which are set inside the write
// transaction.
func (g *Generation) prepare() error {
	switch {
	case g.Format != 0 && g.Format != Format:
		return fmt.Errorf("%w: format %d, want %d", ErrInvalid, g.Format, Format)
	case g.Seq != 0 || g.Parent != nil || !g.Hash.IsZero():
		return fmt.Errorf("%w: seq, parent and hash are set by the store", ErrInvalid)
	case len(g.Signatures) != 0:
		return fmt.Errorf("%w: signatures are not supported", ErrInvalid)
	case g.Target == "":
		return fmt.Errorf("%w: target is empty", ErrInvalid)
	case !validUID(g.TargetUID):
		return fmt.Errorf("%w: targetUid %q is not a UUID in canonical form", ErrInvalid, g.TargetUID)
	case g.CreatedAt.IsZero():
		return fmt.Errorf("%w: createdAt is not set", ErrInvalid)
	case !g.Trigger.Type.valid():
		return fmt.Errorf("%w: unknown trigger %q", ErrInvalid, g.Trigger.Type)
	case !g.Status.valid():
		return fmt.Errorf("%w: unknown status %q", ErrInvalid, g.Status)
	}
	switch {
	case g.Source != nil && g.Trigger.Type != TriggerRevert && g.Trigger.Type != TriggerTrial:
		return fmt.Errorf("%w: only a revert or a trial names a source generation", ErrInvalid)
	case g.Source != nil && (g.Source.Seq < 0 || g.Source.Hash.IsZero()):
		return fmt.Errorf("%w: the source generation needs a number and a hash", ErrInvalid)
	case g.Trial != nil && g.Trigger.Type != TriggerTrial:
		return fmt.Errorf("%w: only a trial generation describes a trial", ErrInvalid)
	case !validApproval(g.Approval):
		return fmt.Errorf("%w: unknown approval %q", ErrInvalid, g.Approval)
	case g.Approval != "" && g.Trigger.Type != TriggerRevert && g.Trigger.Type != TriggerTrial:
		return fmt.Errorf("%w: only a revert or a trial records an approval", ErrInvalid)
	case (g.Trigger.Type == TriggerRun) != (g.Trigger.Outside != nil):
		return fmt.Errorf("%w: a generation of trigger run, and only one, describes the outside run", ErrInvalid)
	case g.Trigger.Outside != nil && (g.Trigger.Outside.Tool == "" || g.Trigger.Outside.ID == ""):
		return fmt.Errorf("%w: an outside run needs a tool and an ID", ErrInvalid)
	case g.Trigger.Type == TriggerTrial && g.Trial == nil:
		return fmt.Errorf("%w: a trial generation needs its trial", ErrInvalid)
	case g.Trial != nil && (g.Trial.ID == "" || g.Trial.Window <= 0 || g.Trial.ExpiresAt.IsZero() || !validTrialOutcome(g.Trial.Outcome)):
		return fmt.Errorf("%w: a trial needs an ID, a window, an end and a known outcome", ErrInvalid)
	}
	for _, c := range g.Changes {
		if c.ID == "" || c.Op == "" || !validChangeResult(c.Result) {
			return fmt.Errorf("%w: a change needs an object, an operation and a known result", ErrInvalid)
		}
	}
	for id := range g.Objects {
		kind, rest, ok := strings.Cut(id, "/")
		if !ok || kind == "" || rest == "" {
			return fmt.Errorf("%w: object identity %q is not Kind/identity", ErrInvalid, id)
		}
	}
	if g.Observation != nil {
		for _, n := range g.Observation.NotRead {
			if n.Kind == "" || !strings.HasPrefix(n.Source, "/") || n.PassID == "" || len(n.Objects) == 0 {
				return fmt.Errorf("%w: a source not read needs a kind, an absolute path, a pass and objects", ErrInvalid)
			}
			if n.Kept != "" && n.Kept != KeptContent && n.Kept != KeptPackageCheck {
				return fmt.Errorf("%w: a source not read keeps %q, which is not known", ErrInvalid, n.Kept)
			}
			for _, id := range n.Objects {
				if _, ok := g.Objects[id]; !ok || !strings.HasPrefix(id, n.Kind+"/") {
					return fmt.Errorf("%w: object %s, kept as not read, is not a %s object of the generation", ErrInvalid, id, n.Kind)
				}
			}
		}
	}
	g.Format = Format
	g.CreatedAt = g.CreatedAt.UTC()
	if g.Objects == nil {
		g.Objects = map[string]canonical.Digest{}
	}
	if g.Changes == nil {
		g.Changes = []Change{}
	}
	if g.Attribution == nil {
		g.Attribution = []json.RawMessage{}
	}
	g.Signatures = []json.RawMessage{}
	if g.Trial != nil {
		t := *g.Trial
		t.ExpiresAt = t.ExpiresAt.UTC()
		g.Trial = &t
	}
	if g.Observation != nil {
		// A copy, so the caller's value is left as it was.
		o := *g.Observation
		g.Observation = &o
		o.StartedAt = o.StartedAt.UTC()
		o.FinishedAt = o.FinishedAt.UTC()
		if o.KindsRead == nil {
			o.KindsRead = []string{}
		}
		if o.KindsFailed == nil {
			o.KindsFailed = []string{}
		}
		if len(o.Facts) == 0 {
			o.Facts = json.RawMessage("{}")
		}
	}
	return nil
}

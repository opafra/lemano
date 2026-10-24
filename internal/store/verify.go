// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/crypto"
)

// BreakKind is the kind of problem that breaks a chain.
type BreakKind string

// Kinds of breaks, in the order Verify checks each generation.
const (
	// BreakMissingParent: the generation's parent is not stored, because
	// one or more generations before it are missing, or its parent field
	// does not name the generation before it.
	BreakMissingParent BreakKind = "missing-parent"
	// BreakMalformed: the stored document is not canonical JSON, is not a
	// generation of this format, or disagrees with the row that holds it.
	BreakMalformed BreakKind = "malformed"
	// BreakHashMismatch: the document does not match its hash, or its
	// parent hash does not match the generation before it.
	BreakHashMismatch BreakKind = "hash-mismatch"
	// BreakMissingObject: an object record the generation lists is
	// missing, or no longer matches its hash.
	BreakMissingObject BreakKind = "missing-object"
	// BreakMissingBlob: a blob an object record refers to is missing.
	BreakMissingBlob BreakKind = "missing-blob"
)

// Break is the first place a target's chain fails verification.
type Break struct {
	// Seq is the generation where the chain breaks.
	Seq int64
	// Kind says what is wrong.
	Kind BreakKind
	// Detail explains it. It names hashes, numbers and object identities,
	// never content.
	Detail string
}

func (b *Break) String() string {
	return fmt.Sprintf("generation %d: %s: %s", b.Seq, b.Kind, b.Detail)
}

// VerifyReport is the result of verifying one target's chain.
type VerifyReport struct {
	Target string
	// Generations is the number of generations checked before the first
	// break, or in all if there is none.
	Generations int
	// Objects and Blobs count the distinct records found and checked.
	Objects int
	Blobs   int
	// Break is the first break, or nil when the whole chain verifies.
	Break *Break
}

// OK reports whether the chain verified without a break.
func (r *VerifyReport) OK() bool {
	return r.Break == nil
}

// Verify walks the chain of target from generation 0 and reports the first
// break: a generation missing before another, a document that does not
// match its hash or is not in the stored form, a parent hash that does not
// match the generation before it, or an object record or blob that is
// missing. Object records are checked against their hashes; blobs are
// checked for presence, not decrypted. The walk reads one snapshot of the
// store, so writes made meanwhile do not disturb it.
//
// The returned error is for failures to read the store; a break is
// reported in the VerifyReport. A target with no generations verifies.
func (s *Store) Verify(ctx context.Context, target string) (*VerifyReport, error) {
	tx, err := s.reader.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("verify %s: %w", target, err)
	}
	defer rollback(tx)

	v := &verifier{
		tx:      tx,
		report:  &VerifyReport{Target: target},
		objects: map[canonical.Digest]bool{},
		blobs:   map[crypto.KeyedHash]bool{},
	}
	if err := v.walk(ctx, target); err != nil {
		return nil, fmt.Errorf("verify %s: %w", target, err)
	}
	return v.report, nil
}

type verifier struct {
	tx      *sql.Tx
	report  *VerifyReport
	objects map[canonical.Digest]bool
	blobs   map[crypto.KeyedHash]bool
}

// genRow is one row of the generations table.
type genRow struct {
	seq        int64
	hash       string
	parentHash sql.NullString
	createdAt  int64
	trigger    string
	status     string
	passID     sql.NullString
	doc        string
}

func (v *verifier) walk(ctx context.Context, target string) error {
	rows, err := v.tx.QueryContext(ctx, `SELECT seq, hash, parent_hash, created_at, trigger_type, status, pass_id, document
		FROM generations WHERE target = ? ORDER BY seq`, target)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	var (
		want     int64
		prevHash canonical.Digest
		gens     []genRow
	)
	// The rows are read first and checked after, so the object lookups
	// below do not interleave with an open result set.
	for rows.Next() {
		var r genRow
		if err := rows.Scan(&r.seq, &r.hash, &r.parentHash, &r.createdAt, &r.trigger, &r.status, &r.passID, &r.doc); err != nil {
			return err
		}
		gens = append(gens, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	for _, r := range gens {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.seq != want {
			v.fail(r.seq, BreakMissingParent, fmt.Sprintf("generation %d is missing", want))
			return nil
		}
		b, h, err := v.checkGeneration(ctx, target, r, prevHash)
		if err != nil {
			return err
		}
		if b != nil {
			v.report.Break = b
			return nil
		}
		v.report.Generations++
		prevHash = h
		want++
	}
	return nil
}

func (v *verifier) fail(seq int64, kind BreakKind, detail string) {
	v.report.Break = &Break{Seq: seq, Kind: kind, Detail: detail}
}

// checkGeneration checks one generation against its row, its predecessor
// and the records it lists. It returns the generation's hash when it
// passes.
func (v *verifier) checkGeneration(ctx context.Context, target string, r genRow, prevHash canonical.Digest) (*Break, canonical.Digest, error) {
	brk := func(kind BreakKind, format string, args ...any) (*Break, canonical.Digest, error) {
		return &Break{Seq: r.seq, Kind: kind, Detail: fmt.Sprintf(format, args...)}, canonical.Digest{}, nil
	}
	doc := []byte(r.doc)
	if err := checkCanonical(doc); err != nil {
		return brk(BreakMalformed, "the document is not canonical JSON")
	}
	computed, err := generationHash(doc)
	if err != nil {
		return brk(BreakMalformed, "the document is not a JSON object")
	}
	var g Generation
	if err := json.Unmarshal(doc, &g); err != nil {
		return brk(BreakMalformed, "the document is not a generation")
	}
	if g.Hash != computed {
		return brk(BreakHashMismatch, "the document hashes to %s but records %s", computed, g.Hash)
	}
	if r.hash != computed.String() {
		return brk(BreakHashMismatch, "the document hashes to %s but its row records %s", computed, r.hash)
	}
	if _, err := decodeGeneration(doc); err != nil {
		return brk(BreakMalformed, "the document is not a format %d generation", Format)
	}
	switch {
	case g.Target != target || g.Seq != r.seq:
		return brk(BreakMalformed, "the document is generation %d of another target or number", g.Seq)
	case g.CreatedAt.UnixMilli() != r.createdAt || string(g.Trigger.Type) != r.trigger || string(g.Status) != r.status:
		return brk(BreakMalformed, "the row's summary columns disagree with the document")
	case observedPass(g) != r.passID.String:
		return brk(BreakMalformed, "the row's pass ID disagrees with the document")
	}

	if r.seq == 0 {
		if g.Parent != nil || r.parentHash.Valid {
			return brk(BreakMalformed, "generation 0 names a parent")
		}
	} else {
		switch {
		case g.Parent == nil || g.Parent.Seq != r.seq-1:
			return brk(BreakMissingParent, "the parent field does not name generation %d", r.seq-1)
		case g.Parent.Hash != prevHash:
			return brk(BreakHashMismatch, "the parent hash %s does not match generation %d, which hashes to %s", g.Parent.Hash, r.seq-1, prevHash)
		case r.parentHash.String != prevHash.String():
			return brk(BreakMalformed, "the row's parent hash disagrees with the document")
		}
	}

	for _, id := range slices.Sorted(maps.Keys(g.Objects)) {
		kind, detail, err := v.checkObject(ctx, id, g.Objects[id])
		if err != nil {
			return nil, canonical.Digest{}, err
		}
		if kind != "" {
			return brk(kind, "%s", detail)
		}
	}
	return nil, computed, nil
}

func observedPass(g Generation) string {
	if g.Observation == nil {
		return ""
	}
	return g.Observation.PassID
}

// checkObject checks one object record and the blobs it refers to, once
// per record across the whole walk. It returns an empty kind when they
// pass, or the kind of break and its detail.
func (v *verifier) checkObject(ctx context.Context, id string, h canonical.Digest) (BreakKind, string, error) {
	if v.objects[h] {
		return "", "", nil
	}
	doc, err := readObject(ctx, v.tx, h)
	if errors.Is(err, ErrNotFound) {
		return BreakMissingObject, fmt.Sprintf("object %s (%s) is missing", h, id), nil
	}
	if err != nil {
		return "", "", err
	}
	if err := checkObject(h, doc); err != nil {
		return BreakMissingObject, fmt.Sprintf("object %s (%s) does not match its hash", h, id), nil
	}
	refs, err := blobRefs(doc)
	if err != nil {
		return BreakMissingObject, fmt.Sprintf("object %s (%s) has an invalid blob reference", h, id), nil
	}
	for _, ref := range refs {
		if v.blobs[ref] {
			continue
		}
		ok, err := exists(ctx, v.tx, "SELECT 1 FROM blobs WHERE hash = ?", ref.String())
		if err != nil {
			return "", "", err
		}
		if !ok {
			return BreakMissingBlob, fmt.Sprintf("blob %s of object %s (%s) is missing", ref, h, id), nil
		}
		v.blobs[ref] = true
		v.report.Blobs++
	}
	v.objects[h] = true
	v.report.Objects++
	return "", "", nil
}

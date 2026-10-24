// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/opafra/lemano/internal/canonical"
)

// GenerationSummary is the part of a generation that a history listing
// shows, read without decoding the generation.
type GenerationSummary struct {
	Seq       int64
	Hash      canonical.Digest
	CreatedAt time.Time
	Trigger   TriggerType
	Status    Status
	// PassID is the pass behind the observed side, if any.
	PassID string
}

// AppendGeneration writes g as the next generation of its target and
// returns it as stored, with Format, Seq, Parent and Hash filled in. The
// caller leaves Seq, Parent, Hash and Signatures empty: the store numbers
// the generation and chains it to the latest one inside the same write
// transaction, so two writers can never produce the same number.
//
// Every object g lists must already be stored (PutObject), and the target
// must exist (PutTarget). If pass is not nil it is recorded in the same
// transaction with its Generation set to the new number, so a pass and the
// generation it wrote are committed together.
//
// The store records what it is given: deciding whether a pass deserves a
// new generation is the caller's business.
func (s *Store) AppendGeneration(ctx context.Context, g Generation, pass *Pass) (Generation, error) {
	if err := g.prepare(); err != nil {
		return Generation{}, fmt.Errorf("append generation: %w", err)
	}
	var p Pass
	if pass != nil {
		p = *pass
		if p.Target != g.Target {
			return Generation{}, fmt.Errorf("append generation: %w: the pass is for target %q", ErrInvalid, p.Target)
		}
		if err := p.prepare(); err != nil {
			return Generation{}, fmt.Errorf("append generation: %w", err)
		}
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return Generation{}, fmt.Errorf("append generation: %w", err)
	}
	defer rollback(tx)

	var parentSeq int64
	var parentHash string
	err = tx.QueryRowContext(ctx,
		"SELECT seq, hash FROM generations WHERE target = ? ORDER BY seq DESC LIMIT 1",
		g.Target).Scan(&parentSeq, &parentHash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		g.Seq = 0
	case err != nil:
		return Generation{}, fmt.Errorf("append generation: read latest: %w", err)
	default:
		h, err := canonical.ParseDigest(parentHash)
		if err != nil {
			return Generation{}, fmt.Errorf("append generation: latest generation of %s: %w: %w", g.Target, ErrCorrupt, err)
		}
		g.Seq = parentSeq + 1
		g.Parent = &Parent{Seq: parentSeq, Hash: h}
	}

	for id, h := range g.Objects {
		ok, err := exists(ctx, tx, "SELECT 1 FROM objects WHERE hash = ?", h.String())
		if err != nil {
			return Generation{}, fmt.Errorf("append generation: %w", err)
		}
		if !ok {
			return Generation{}, fmt.Errorf("append generation: object %s (%s): %w", h, id, ErrNotFound)
		}
	}

	doc, err := sealGeneration(&g)
	if err != nil {
		return Generation{}, fmt.Errorf("append generation: %w", err)
	}
	var parentCol, passCol any
	if g.Parent != nil {
		parentCol = g.Parent.Hash.String()
	}
	if g.Observation != nil && g.Observation.PassID != "" {
		passCol = g.Observation.PassID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO generations
		(target, seq, hash, parent_hash, created_at, trigger_type, status, pass_id, document)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.Target, g.Seq, g.Hash.String(), parentCol, g.CreatedAt.UnixMilli(),
		string(g.Trigger.Type), string(g.Status), passCol, string(doc)); err != nil {
		return Generation{}, fmt.Errorf("append generation %d of %s: %w", g.Seq, g.Target, err)
	}
	if pass != nil {
		seq := g.Seq
		p.Generation = &seq
		if err := insertPass(ctx, tx, p); err != nil {
			return Generation{}, fmt.Errorf("append generation: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return Generation{}, fmt.Errorf("append generation: commit: %w", err)
	}
	if pass != nil {
		*pass = p
	}
	return g, nil
}

// LatestGeneration returns the newest generation of target, or an error
// wrapping ErrNotFound if it has none.
func (s *Store) LatestGeneration(ctx context.Context, target string) (Generation, error) {
	var doc string
	err := s.reader.QueryRowContext(ctx,
		"SELECT document FROM generations WHERE target = ? ORDER BY seq DESC LIMIT 1",
		target).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return Generation{}, fmt.Errorf("latest generation of %s: %w", target, ErrNotFound)
	}
	if err != nil {
		return Generation{}, fmt.Errorf("latest generation of %s: %w", target, err)
	}
	return readGeneration(target, -1, doc)
}

// Generation returns generation seq of target, or an error wrapping
// ErrNotFound.
func (s *Store) Generation(ctx context.Context, target string, seq int64) (Generation, error) {
	var doc string
	err := s.reader.QueryRowContext(ctx,
		"SELECT document FROM generations WHERE target = ? AND seq = ?",
		target, seq).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return Generation{}, fmt.Errorf("generation %d of %s: %w", seq, target, ErrNotFound)
	}
	if err != nil {
		return Generation{}, fmt.Errorf("generation %d of %s: %w", seq, target, err)
	}
	return readGeneration(target, seq, doc)
}

// readGeneration decodes a stored document and checks that it is the
// generation the row claims to be. seq -1 accepts any number.
func readGeneration(target string, seq int64, doc string) (Generation, error) {
	g, err := decodeGeneration([]byte(doc))
	if err != nil {
		return Generation{}, fmt.Errorf("read generation of %s: %w", target, err)
	}
	if g.Target != target || (seq >= 0 && g.Seq != seq) {
		return Generation{}, fmt.Errorf("read generation of %s: %w: the document names generation %d of %s", target, ErrCorrupt, g.Seq, g.Target)
	}
	return g, nil
}

// History lists the generations of target, oldest first. It reads the
// summary columns only; Verify checks them against the documents.
func (s *Store) History(ctx context.Context, target string) ([]GenerationSummary, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT seq, hash, created_at, trigger_type, status, pass_id
		FROM generations WHERE target = ? ORDER BY seq`, target)
	if err != nil {
		return nil, fmt.Errorf("history of %s: %w", target, err)
	}
	defer func() { _ = rows.Close() }()
	out := []GenerationSummary{}
	for rows.Next() {
		var (
			sum     GenerationSummary
			hash    string
			created int64
			trigger string
			status  string
			passID  sql.NullString
		)
		if err := rows.Scan(&sum.Seq, &hash, &created, &trigger, &status, &passID); err != nil {
			return nil, fmt.Errorf("history of %s: %w", target, err)
		}
		if sum.Hash, err = canonical.ParseDigest(hash); err != nil {
			return nil, fmt.Errorf("history of %s: generation %d: %w: %w", target, sum.Seq, ErrCorrupt, err)
		}
		sum.CreatedAt = time.UnixMilli(created).UTC()
		sum.Trigger = TriggerType(trigger)
		sum.Status = Status(status)
		sum.PassID = passID.String
		out = append(out, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("history of %s: %w", target, err)
	}
	return out, nil
}

// exists reports whether query, which selects at most one row, finds one.
func exists(ctx context.Context, q querier, query string, args ...any) (bool, error) {
	var one int
	err := q.QueryRowContext(ctx, query, args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

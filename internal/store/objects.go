// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/crypto"
)

// blobRefPrefix starts the value of a "ref" member that points to a blob,
// as object records write content: {"ref": "blob:hmac-sha256:<hex>"}.
const blobRefPrefix = "blob:"

// PutObject stores an object record and returns its hash, the SHA-256 of
// its canonical JSON, which is also its key. record is anything
// canonical.Marshal accepts, including JSON text as json.RawMessage. A
// record already stored is not written again, so any number of
// generations can list it at the cost of one copy.
//
// Every blob the record refers to must already be stored (PutBlob).
func (s *Store) PutObject(ctx context.Context, record any) (canonical.Digest, error) {
	doc, err := canonical.Marshal(record)
	if err != nil {
		return canonical.Digest{}, fmt.Errorf("put object: %w: %w", ErrInvalid, err)
	}
	if !bytes.HasPrefix(doc, []byte("{")) {
		return canonical.Digest{}, fmt.Errorf("put object: %w: a record is a JSON object", ErrInvalid)
	}
	h := canonical.Sum(doc)
	refs, err := blobRefs(doc)
	if err != nil {
		return canonical.Digest{}, fmt.Errorf("put object %s: %w: %w", h, ErrInvalid, err)
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return canonical.Digest{}, fmt.Errorf("put object %s: %w", h, err)
	}
	defer rollback(tx)
	for _, ref := range refs {
		ok, err := exists(ctx, tx, "SELECT 1 FROM blobs WHERE hash = ?", ref.String())
		if err != nil {
			return canonical.Digest{}, fmt.Errorf("put object %s: %w", h, err)
		}
		if !ok {
			return canonical.Digest{}, fmt.Errorf("put object %s: blob %s: %w", h, ref, ErrNotFound)
		}
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO objects (hash, document) VALUES (?, ?) ON CONFLICT (hash) DO NOTHING",
		h.String(), string(doc)); err != nil {
		return canonical.Digest{}, fmt.Errorf("put object %s: %w", h, err)
	}
	if err := tx.Commit(); err != nil {
		return canonical.Digest{}, fmt.Errorf("put object %s: commit: %w", h, err)
	}
	return h, nil
}

// PutObjects stores many object records in one transaction, as PutObject
// stores one, and returns their hashes in order. A pass stores every
// object it read this way: one commit instead of one per object.
func (s *Store) PutObjects(ctx context.Context, records []any) ([]canonical.Digest, error) {
	type prepared struct {
		h    canonical.Digest
		doc  []byte
		refs []crypto.KeyedHash
	}
	all := make([]prepared, len(records))
	for i, record := range records {
		doc, err := canonical.Marshal(record)
		if err != nil {
			return nil, fmt.Errorf("put objects: %w: %w", ErrInvalid, err)
		}
		if !bytes.HasPrefix(doc, []byte("{")) {
			return nil, fmt.Errorf("put objects: %w: a record is a JSON object", ErrInvalid)
		}
		h := canonical.Sum(doc)
		refs, err := blobRefs(doc)
		if err != nil {
			return nil, fmt.Errorf("put object %s: %w: %w", h, ErrInvalid, err)
		}
		all[i] = prepared{h: h, doc: doc, refs: refs}
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("put objects: %w", err)
	}
	defer rollback(tx)
	out := make([]canonical.Digest, len(all))
	for i, p := range all {
		for _, ref := range p.refs {
			ok, err := exists(ctx, tx, "SELECT 1 FROM blobs WHERE hash = ?", ref.String())
			if err != nil {
				return nil, fmt.Errorf("put object %s: %w", p.h, err)
			}
			if !ok {
				return nil, fmt.Errorf("put object %s: blob %s: %w", p.h, ref, ErrNotFound)
			}
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO objects (hash, document) VALUES (?, ?) ON CONFLICT (hash) DO NOTHING",
			p.h.String(), string(p.doc)); err != nil {
			return nil, fmt.Errorf("put object %s: %w", p.h, err)
		}
		out[i] = p.h
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("put objects: commit: %w", err)
	}
	return out, nil
}

// Object returns the canonical JSON of the object record with hash h, or
// an error wrapping ErrNotFound. A record that no longer matches its hash
// gives ErrCorrupt.
func (s *Store) Object(ctx context.Context, h canonical.Digest) (json.RawMessage, error) {
	doc, err := readObject(ctx, s.reader, h)
	if err != nil {
		return nil, fmt.Errorf("object %s: %w", h, err)
	}
	if err := checkObject(h, doc); err != nil {
		return nil, fmt.Errorf("object %s: %w", h, err)
	}
	return json.RawMessage(doc), nil
}

func readObject(ctx context.Context, q querier, h canonical.Digest) ([]byte, error) {
	var doc string
	err := q.QueryRowContext(ctx, "SELECT document FROM objects WHERE hash = ?", h.String()).Scan(&doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return []byte(doc), nil
}

// checkObject fails unless doc is canonical and hashes to h.
func checkObject(h canonical.Digest, doc []byte) error {
	if err := checkCanonical(doc); err != nil {
		return err
	}
	if canonical.Sum(doc) != h {
		return fmt.Errorf("%w: the record does not match its hash", ErrCorrupt)
	}
	return nil
}

// blobRefs returns the blobs a record refers to: the value of every
// member named "ref" that starts with "blob:", at any depth, sorted and
// without repeats. A "ref" that starts with "blob:" but does not hold a valid
// keyed hash is an error.
func blobRefs(doc []byte) ([]crypto.KeyedHash, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("decode record: %w", err)
	}
	var refs []crypto.KeyedHash
	var walk func(v any) error
	walk = func(v any) error {
		switch x := v.(type) {
		case map[string]any:
			if s, ok := x["ref"].(string); ok {
				if rest, ok := strings.CutPrefix(s, blobRefPrefix); ok {
					h, err := crypto.ParseKeyedHash(rest)
					if err != nil {
						return fmt.Errorf("blob reference: %w", err)
					}
					refs = append(refs, h)
				}
			}
			for _, child := range x {
				if err := walk(child); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range x {
				if err := walk(child); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(v); err != nil {
		return nil, err
	}
	slices.SortFunc(refs, func(a, b crypto.KeyedHash) int { return bytes.Compare(a[:], b[:]) })
	return slices.Compact(refs), nil
}

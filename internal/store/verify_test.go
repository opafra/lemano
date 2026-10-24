// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/canonical"
)

// chainFixture is a target with four generations. Generations 1 to 3 list
// an object record that refers to a blob; generation 0 lists none.
type chainFixture struct {
	s      *Store
	gens   []Generation
	object canonical.Digest
	blob   string
}

func newChain(t *testing.T) chainFixture {
	t.Helper()
	ctx := context.Background()
	s := newTestStore(t)
	putTestTarget(t, s, "web-07")
	content := []byte("PermitRootLogin no\n")
	id, err := s.PutBlob(ctx, content)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.PutObject(ctx, json.RawMessage(`{"kind":"File","id":"/etc/ssh/sshd_config","status":{"content":{"ref":"blob:`+id.String()+`"},"mode":"0644"}}`))
	if err != nil {
		t.Fatal(err)
	}
	f := chainFixture{s: s, object: obj, blob: id.String()}
	for i := range 4 {
		var objects map[string]canonical.Digest
		if i > 0 {
			objects = map[string]canonical.Digest{"File//etc/ssh/sshd_config": obj}
		}
		g := testGeneration("web-07", fmt.Sprintf("web-07-%d", i), objects)
		g.CreatedAt = testTime.Add(time.Duration(i) * time.Hour)
		f.gens = append(f.gens, mustAppend(t, s, g))
	}
	return f
}

func verify(t *testing.T, s *Store) *VerifyReport {
	t.Helper()
	r, err := s.Verify(context.Background(), "web-07")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return r
}

func TestVerifyIntact(t *testing.T) {
	f := newChain(t)
	r := verify(t, f.s)
	if !r.OK() {
		t.Fatalf("an untouched chain breaks: %s", r.Break)
	}
	if r.Generations != 4 || r.Objects != 1 || r.Blobs != 1 {
		t.Errorf("checked %d generations, %d objects, %d blobs; want 4, 1, 1", r.Generations, r.Objects, r.Blobs)
	}

	empty, err := f.s.Verify(context.Background(), "nowhere")
	if err != nil || !empty.OK() || empty.Generations != 0 {
		t.Errorf("Verify of a target without generations = %+v, %v; want OK", empty, err)
	}
}

// TestVerifyOneByteChanged is acceptance item 4: changing any single byte
// of a stored generation's JSON makes Verify name that generation.
func TestVerifyOneByteChanged(t *testing.T) {
	f := newChain(t)
	ctx := context.Background()
	// Every byte of a middle generation, which has a parent, a successor
	// and objects; every 16th byte of the first and the last. Each change
	// is a committed write, so the full run would be slow.
	for _, tt := range []struct{ seq, step int64 }{{2, 1}, {0, 16}, {3, 16}} {
		seq := tt.seq
		var doc string
		if err := f.s.reader.QueryRowContext(ctx, "SELECT document FROM generations WHERE target = 'web-07' AND seq = ?", seq).Scan(&doc); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(doc); i += int(tt.step) {
			b := []byte(doc)
			b[i] ^= 0x01
			rawExec(t, f.s, "UPDATE generations SET document = ? WHERE target = 'web-07' AND seq = ?", string(b), seq)
			r := verify(t, f.s)
			if r.OK() {
				t.Fatalf("generation %d with byte %d changed verifies", seq, i)
			}
			if r.Break.Seq != seq {
				t.Fatalf("generation %d with byte %d changed: break reported at %d (%s)", seq, i, r.Break.Seq, r.Break)
			}
		}
		rawExec(t, f.s, "UPDATE generations SET document = ? WHERE target = 'web-07' AND seq = ?", doc, seq)
		if r := verify(t, f.s); !r.OK() {
			t.Fatalf("restored chain breaks: %s", r.Break)
		}
	}
}

func TestVerifyBreaks(t *testing.T) {
	tests := []struct {
		name     string
		tamper   func(t *testing.T, f chainFixture)
		wantSeq  int64
		wantKind BreakKind
	}{
		{
			name:     "value changed",
			tamper:   func(t *testing.T, f chainFixture) { replaceInDoc(t, f.s, 1, `"web-07-1"`, `"web-07-X"`) },
			wantSeq:  1,
			wantKind: BreakHashMismatch,
		},
		{
			name:     "member added",
			tamper:   func(t *testing.T, f chainFixture) { replaceInDoc(t, f.s, 2, `{"attribution"`, `{"a":1,"attribution"`) },
			wantSeq:  2,
			wantKind: BreakHashMismatch,
		},
		{
			name:     "not JSON",
			tamper:   func(t *testing.T, f chainFixture) { replaceInDoc(t, f.s, 2, `{"attribution"`, `{"attribution`) },
			wantSeq:  2,
			wantKind: BreakMalformed,
		},
		{
			name:     "first generation missing",
			tamper:   func(t *testing.T, f chainFixture) { rawExec(t, f.s, "DELETE FROM generations WHERE seq = 0") },
			wantSeq:  1,
			wantKind: BreakMissingParent,
		},
		{
			name:     "middle generation missing",
			tamper:   func(t *testing.T, f chainFixture) { rawExec(t, f.s, "DELETE FROM generations WHERE seq = 2") },
			wantSeq:  3,
			wantKind: BreakMissingParent,
		},
		{
			name: "generation rewritten with a valid hash",
			// The rewritten generation is self-consistent; its successor's
			// parent hash gives it away.
			tamper: func(t *testing.T, f chainFixture) {
				g := f.gens[1]
				g.Observation.Facts = json.RawMessage(`{"hostname":"forged"}`)
				resealRow(t, f.s, g)
			},
			wantSeq:  2,
			wantKind: BreakHashMismatch,
		},
		{
			name: "parent field renumbered",
			tamper: func(t *testing.T, f chainFixture) {
				g := f.gens[2]
				g.Parent = &Parent{Seq: 0, Hash: f.gens[1].Hash}
				resealRow(t, f.s, g)
			},
			wantSeq:  2,
			wantKind: BreakMissingParent,
		},
		{
			name: "hash column changed",
			tamper: func(t *testing.T, f chainFixture) {
				rawExec(t, f.s, "UPDATE generations SET hash = ? WHERE seq = 1", f.gens[0].Hash.String()+"x")
			},
			wantSeq:  1,
			wantKind: BreakHashMismatch,
		},
		{
			name: "summary column changed",
			tamper: func(t *testing.T, f chainFixture) {
				rawExec(t, f.s, "UPDATE generations SET status = 'failed' WHERE seq = 3")
			},
			wantSeq:  3,
			wantKind: BreakMalformed,
		},
		{
			name:     "object missing",
			tamper:   func(t *testing.T, f chainFixture) { rawExec(t, f.s, "DELETE FROM objects") },
			wantSeq:  1,
			wantKind: BreakMissingObject,
		},
		{
			name: "object altered",
			tamper: func(t *testing.T, f chainFixture) {
				rawExec(t, f.s, "UPDATE objects SET document = replace(document, '0644', '0666')")
			},
			wantSeq:  1,
			wantKind: BreakMissingObject,
		},
		{
			name:     "blob missing",
			tamper:   func(t *testing.T, f chainFixture) { rawExec(t, f.s, "DELETE FROM blobs") },
			wantSeq:  1,
			wantKind: BreakMissingBlob,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newChain(t)
			tt.tamper(t, f)
			r := verify(t, f.s)
			if r.OK() {
				t.Fatal("the tampered chain verifies")
			}
			if r.Break.Seq != tt.wantSeq || r.Break.Kind != tt.wantKind {
				t.Errorf("break = %s, want generation %d: %s", r.Break, tt.wantSeq, tt.wantKind)
			}
			if r.Generations != int(tt.wantSeq) && tt.wantKind != BreakMissingParent {
				t.Errorf("%d generations checked before the break, want %d", r.Generations, tt.wantSeq)
			}
		})
	}
}

// replaceInDoc replaces the first occurrence of old in the document of
// generation seq with replacement.
func replaceInDoc(t *testing.T, s *Store, seq int64, old, replacement string) {
	t.Helper()
	rawExec(t, s, "UPDATE generations SET document = replace(document, ?, ?) WHERE target = 'web-07' AND seq = ?", old, replacement, seq)
	var changes int
	if err := s.reader.QueryRowContext(context.Background(), "SELECT instr(document, ?) FROM generations WHERE target = 'web-07' AND seq = ?", replacement, seq).Scan(&changes); err != nil || changes == 0 {
		t.Fatalf("the replacement of %q did not apply (%v)", old, err)
	}
}

// resealRow rewrites a stored generation with g, hashed afresh, in both
// the document and the hash column, as someone who knows the format
// could.
func resealRow(t *testing.T, s *Store, g Generation) {
	t.Helper()
	doc, err := sealGeneration(&g)
	if err != nil {
		t.Fatal(err)
	}
	rawExec(t, s, "UPDATE generations SET document = ?, hash = ? WHERE target = ? AND seq = ?", string(doc), g.Hash.String(), g.Target, g.Seq)
}

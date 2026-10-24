// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"testing"

	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/crypto"
)

// FuzzDecodeGeneration feeds arbitrary bytes to the decoder of stored
// generations. It must never panic, and whatever it accepts must be
// exactly a document this package would write: encoding the result again
// gives the same bytes and the same hash.
func FuzzDecodeGeneration(f *testing.F) {
	g := testGeneration("web-07", "web-07", map[string]canonical.Digest{"Package/nginx": canonical.Sum([]byte("{}"))})
	if err := g.prepare(); err != nil {
		f.Fatal(err)
	}
	doc, err := sealGeneration(&g)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(doc)
	g.Seq = 1
	g.Parent = &Parent{Seq: 0, Hash: g.Hash}
	child, err := sealGeneration(&g)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(child)
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"format":1}`))
	f.Add([]byte(`[]`))
	f.Add(doc[:len(doc)/2])

	f.Fuzz(func(t *testing.T, data []byte) {
		got, err := decodeGeneration(data)
		if err != nil {
			return
		}
		again, err := canonical.Marshal(got)
		if err != nil {
			t.Fatalf("an accepted generation does not encode: %v", err)
		}
		if !bytes.Equal(again, data) {
			t.Fatalf("an accepted generation encodes to other bytes")
		}
		h, err := generationHash(again)
		if err != nil || h != got.Hash {
			t.Fatalf("an accepted generation does not match its hash")
		}
	})
}

// FuzzBlobRefs feeds arbitrary JSON to the blob reference scanner. It must
// never panic, and what it returns must be sorted without repeats, so that
// Verify reports the same first break every time.
func FuzzBlobRefs(f *testing.F) {
	h := crypto.KeyedHash{7}
	f.Add([]byte(`{"status":{"content":{"ref":"blob:` + h.String() + `"}}}`))
	f.Add([]byte(`{"ref":"blob:hmac-sha256:00"}`))
	f.Add([]byte(`[{"ref":1},{"ref":"blob:"}]`))
	f.Add([]byte(`{"a":[[[{"ref":"blob:` + h.String() + `"}]]],"b":{"ref":"blob:` + h.String() + `"}}`))

	f.Fuzz(func(t *testing.T, data []byte) {
		refs, err := blobRefs(data)
		if err != nil {
			return
		}
		for i := 1; i < len(refs); i++ {
			if bytes.Compare(refs[i-1][:], refs[i][:]) >= 0 {
				t.Fatalf("references are not sorted without repeats")
			}
		}
	})
}

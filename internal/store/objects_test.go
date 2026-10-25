// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/crypto"
)

func countRows(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.reader.QueryRowContext(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPutObjectDeduplicates(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	// One record, spelled three ways, is one object.
	spellings := []any{
		json.RawMessage(`{"kind":"Package","id":"nginx","status":{"version":"1.22.1-9","manual":true}}`),
		json.RawMessage("{ \"status\": {\"manual\": true, \"version\": \"1.22.1-9\"},\n \"id\": \"nginx\", \"kind\": \"Package\" }"),
		map[string]any{"id": "nginx", "kind": "Package", "status": map[string]any{"manual": true, "version": "1.22.1-9"}},
	}
	var first canonical.Digest
	for i, rec := range spellings {
		h, err := s.PutObject(ctx, rec)
		if err != nil {
			t.Fatalf("PutObject(%d): %v", i, err)
		}
		if i == 0 {
			first = h
		} else if h != first {
			t.Errorf("spelling %d hashes to %s, want %s", i, h, first)
		}
	}
	if n := countRows(t, s, "objects"); n != 1 {
		t.Errorf("%d object rows, want 1", n)
	}

	got, err := s.Object(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"nginx","kind":"Package","status":{"manual":true,"version":"1.22.1-9"}}`
	if string(got) != want {
		t.Errorf("Object = %s, want %s", got, want)
	}
	if canonical.Sum(got) != first {
		t.Error("the object's key is not the SHA-256 of its canonical form")
	}
}

func TestPutObjectBlobReferences(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	content := []byte("PermitRootLogin no\n")
	id := s.BlobHash(content)
	record := json.RawMessage(`{"kind":"File","id":"/etc/ssh/sshd_config","status":{"contentHash":"` + id.String() +
		`","content":{"ref":"blob:` + id.String() + `"}}}`)

	if _, err := s.PutObject(ctx, record); !errors.Is(err, ErrNotFound) {
		t.Fatalf("PutObject before its blob: err = %v, want ErrNotFound", err)
	}
	if _, err := s.PutBlob(ctx, content); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutObject(ctx, record); err != nil {
		t.Errorf("PutObject after its blob: %v", err)
	}
}

func TestPutObjectRejects(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	tests := []struct {
		name   string
		record any
	}{
		{"array", json.RawMessage(`[1,2]`)},
		{"string", "File"},
		{"invalid JSON", json.RawMessage(`{"kind":`)},
		{"duplicate member", json.RawMessage(`{"kind":"File","kind":"Package"}`)},
		{"bad blob reference", json.RawMessage(`{"content":{"ref":"blob:sha256:00"}}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := s.PutObject(ctx, tt.record); !errors.Is(err, ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
		})
	}
	if n := countRows(t, s, "objects"); n != 0 {
		t.Errorf("%d rejected objects were stored", n)
	}
}

func TestObjectNotFoundAndCorrupt(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if _, err := s.Object(ctx, canonical.Sum([]byte("{}"))); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing object: err = %v, want ErrNotFound", err)
	}
	h, err := s.PutObject(ctx, json.RawMessage(`{"kind":"Package","id":"nginx"}`))
	if err != nil {
		t.Fatal(err)
	}
	rawExec(t, s, "UPDATE objects SET document = replace(document, 'nginx', 'nginz')")
	if _, err := s.Object(ctx, h); !errors.Is(err, ErrCorrupt) {
		t.Errorf("altered object: err = %v, want ErrCorrupt", err)
	}
}

func TestBlobRefs(t *testing.T) {
	a := crypto.KeyedHash{1}
	b := crypto.KeyedHash{2}
	tests := []struct {
		name    string
		doc     string
		want    []crypto.KeyedHash
		wantErr bool
	}{
		{"none", `{"kind":"Package","id":"nginx"}`, nil, false},
		{"one", `{"status":{"content":{"ref":"blob:` + a.String() + `"}}}`, []crypto.KeyedHash{a}, false},
		{"nested in arrays, repeated, sorted", `{"x":[{"ref":"blob:` + b.String() + `"},{"y":{"ref":"blob:` + a.String() + `"}},{"ref":"blob:` + b.String() + `"}]}`,
			[]crypto.KeyedHash{a, b}, false},
		{"other refs ignored", `{"ref":"spec:ssh-hardening","content":{"ref":42}}`, nil, false},
		{"malformed blob ref", `{"ref":"blob:hmac-sha256:XYZ"}`, nil, true},
		{"plain hash is not a blob ref", `{"ref":"blob:sha256:` + strings.Repeat("0", 64) + `"}`, nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := blobRefs([]byte(tt.doc))
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("refs (-want +got):\n%s", diff)
			}
		})
	}
}

func TestPutObjects(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	recs := []any{
		map[string]any{"kind": "Sysctl", "id": "a", "status": map[string]any{"live": "1"}},
		map[string]any{"kind": "Sysctl", "id": "b", "status": map[string]any{"live": "2"}},
		map[string]any{"kind": "Sysctl", "id": "a", "status": map[string]any{"live": "1"}},
	}
	hashes, err := s.PutObjects(ctx, recs)
	if err != nil {
		t.Fatal(err)
	}
	if len(hashes) != 3 || hashes[0] != hashes[2] || hashes[0] == hashes[1] {
		t.Errorf("hashes = %v, want one per record, equal for equal records", hashes)
	}
	one, err := s.PutObject(ctx, recs[1])
	if err != nil || one != hashes[1] {
		t.Errorf("PutObject gives %s, %v; PutObjects gave %s", one, err, hashes[1])
	}
	if n := countRows(t, s, "objects"); n != 2 {
		t.Errorf("%d object rows, want 2", n)
	}

	// A record that refers to a missing blob stores nothing at all.
	missing := map[string]any{"kind": "File", "id": "/etc/x", "status": map[string]any{
		"content": map[string]any{"ref": "blob:hmac-sha256:" + strings.Repeat("ab", 32)},
	}}
	if _, err := s.PutObjects(ctx, []any{map[string]any{"kind": "Sysctl", "id": "c"}, missing}); !errors.Is(err, ErrNotFound) {
		t.Errorf("PutObjects with a missing blob: %v, want ErrNotFound", err)
	}
	if n := countRows(t, s, "objects"); n != 2 {
		t.Errorf("%d object rows after a failed batch, want 2", n)
	}
}

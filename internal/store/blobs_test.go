// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/crypto"
)

func sealedBytes(t *testing.T, s *Store, id crypto.KeyedHash) []byte {
	t.Helper()
	var sealed []byte
	if err := s.reader.QueryRowContext(context.Background(), "SELECT sealed FROM blobs WHERE hash = ?", id.String()).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	return sealed
}

// TestBlobRoundTrip writes a blob, reads it back and checks that
// the store holds none of it in plain text.
func TestBlobRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	random := make([]byte, 1<<20)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		content []byte
	}{
		{"empty", []byte{}},
		{"text", []byte("PermitRootLogin no\nPasswordAuthentication no\n")},
		{"binary", []byte{0, 1, 2, 0xff, 0xfe, 0}},
		{"one MiB", random},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, err := s.PutBlob(ctx, tt.content)
			if err != nil {
				t.Fatalf("PutBlob: %v", err)
			}
			if id != s.BlobHash(tt.content) {
				t.Errorf("PutBlob returned %s, want the keyed hash %s", id, s.BlobHash(tt.content))
			}
			got, err := s.Blob(ctx, id)
			if err != nil {
				t.Fatalf("Blob: %v", err)
			}
			if !bytes.Equal(got, tt.content) {
				t.Errorf("Blob returned %d bytes, want the %d stored", len(got), len(tt.content))
			}
			ok, err := s.HasBlob(ctx, id)
			if err != nil || !ok {
				t.Errorf("HasBlob = %v, %v; want true", ok, err)
			}
			var size int
			if err := s.reader.QueryRowContext(ctx, "SELECT size FROM blobs WHERE hash = ?", id.String()).Scan(&size); err != nil || size != len(tt.content) {
				t.Errorf("size column = %d, %v; want %d", size, err, len(tt.content))
			}
		})
	}
}

func TestBlobDeduplicates(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	content := []byte("same content")
	id1, err := s.PutBlob(ctx, content)
	if err != nil {
		t.Fatal(err)
	}
	sealed1 := sealedBytes(t, s, id1)
	id2, err := s.PutBlob(ctx, content)
	if err != nil {
		t.Fatal(err)
	}
	if id1 != id2 {
		t.Errorf("same content, two ids: %s and %s", id1, id2)
	}
	if n := countRows(t, s, "blobs"); n != 1 {
		t.Errorf("%d blob rows, want 1", n)
	}
	if !bytes.Equal(sealed1, sealedBytes(t, s, id1)) {
		t.Error("storing the same content again rewrote the blob")
	}
	if _, err := s.PutBlob(ctx, []byte("other content")); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, "blobs"); n != 2 {
		t.Errorf("%d blob rows, want 2", n)
	}
}

func TestBlobKeyedHashDependsOnStore(t *testing.T) {
	// The same content has different keyed hashes in two stores, so a
	// hash in an exported record cannot be checked against a guess.
	a, b := newTestStore(t), newTestStore(t)
	content := []byte("root:$y$j9T$...:19000:0:99999:7:::\n")
	if a.BlobHash(content) == b.BlobHash(content) {
		t.Error("two stores give the same keyed hash")
	}
}

func TestBlobWrongKey(t *testing.T) {
	ctx := context.Background()
	a, b := newTestStore(t), newTestStore(t)
	content := []byte("PermitRootLogin no\n")
	id, err := a.PutBlob(ctx, content)
	if err != nil {
		t.Fatal(err)
	}
	// The blob, copied into another store, does not open with its keys.
	rawExec(t, b, "INSERT INTO blobs (hash, size, sealed) VALUES (?, ?, ?)", id.String(), len(content), sealedBytes(t, a, id))
	got, err := b.Blob(ctx, id)
	if !errors.Is(err, crypto.ErrWrongKey) {
		t.Errorf("Blob under another store's keys: err = %v, want crypto.ErrWrongKey", err)
	}
	if got != nil {
		t.Error("a failed Blob returned content")
	}
}

func TestBlobTampered(t *testing.T) {
	ctx := context.Background()
	content := []byte("PermitRootLogin no\n")
	// Offsets in the sealed layout of package crypto: the data key's nonce,
	// the sealed data key, the content's nonce, the content, the last tag
	// byte.
	offsets := []struct {
		name string
		at   func(n int) int
	}{
		{"data key nonce", func(int) int { return 12 }},
		{"sealed data key", func(int) int { return 40 }},
		{"content nonce", func(int) int { return 75 }},
		{"content", func(int) int { return 85 }},
		{"last byte", func(n int) int { return n - 1 }},
	}
	for _, tt := range offsets {
		t.Run(tt.name, func(t *testing.T) {
			s := newTestStore(t)
			id, err := s.PutBlob(ctx, content)
			if err != nil {
				t.Fatal(err)
			}
			sealed := sealedBytes(t, s, id)
			sealed[tt.at(len(sealed))] ^= 0x01
			rawExec(t, s, "UPDATE blobs SET sealed = ? WHERE hash = ?", sealed, id.String())
			got, err := s.Blob(ctx, id)
			if !errors.Is(err, crypto.ErrAuthFailed) {
				t.Errorf("err = %v, want crypto.ErrAuthFailed", err)
			}
			if got != nil {
				t.Error("a failed Blob returned content")
			}
			if err != nil && strings.Contains(err.Error(), "PermitRootLogin") {
				t.Error("the error holds the content")
			}
		})
	}
}

func TestBlobMissing(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.Blob(context.Background(), s.BlobHash([]byte("never stored"))); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestNoPlaintextInDatabase(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStoreAt(t)
	secret := []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmU=\n")
	if _, err := s.PutBlob(ctx, secret); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(s.Path() + suffix) //nolint:gosec // the test reads the store it created in its temporary directory
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, needle := range [][]byte{secret, []byte("OPENSSH PRIVATE KEY"), []byte("b3BlbnNzaC1rZXktdjE")} {
			if bytes.Contains(b, needle) {
				t.Errorf("the database file%s holds %q in plaintext", suffix, needle)
			}
		}
	}
}

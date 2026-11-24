// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/crypto"
)

func TestKeptTexts(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	text := []byte("/usr/local/bin/backup --all")

	if err := s.PutKept(ctx, "hmac-sha256:aa", text); err != nil {
		t.Fatal(err)
	}
	// A text stored again is not written again.
	if err := s.PutKept(ctx, "hmac-sha256:aa", text); err != nil {
		t.Fatal(err)
	}
	got, err := s.Kept(ctx, "hmac-sha256:aa")
	if err != nil || !bytes.Equal(got, text) {
		t.Fatalf("Kept = %q, %v", got, err)
	}
	if _, err := s.Kept(ctx, "hmac-sha256:bb"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a text never kept: %v", err)
	}
	if err := s.PutKept(ctx, "hmac-sha256:cc", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("an empty text: %v", err)
	}
	if err := s.PutKept(ctx, "hmac-sha256:cc", []byte(strings.Repeat("a", maxKeptSize+1))); !errors.Is(err, ErrInvalid) {
		t.Errorf("a text too long: %v", err)
	}

	// The text is nowhere in the store's files, the write-ahead log
	// included.
	entries, err := os.ReadDir(filepath.Dir(s.Path()))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(s.Path()), e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, text) {
			t.Errorf("%s holds the plaintext", e.Name())
		}
	}
}

// A kept text copied under another hash fails to open: the hash is
// authenticated with it.
func TestKeptTextMovedToAnotherHash(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if err := s.PutKept(ctx, "hmac-sha256:aa", []byte("text of a")); err != nil {
		t.Fatal(err)
	}
	if err := s.PutKept(ctx, "hmac-sha256:bb", []byte("text of b")); err != nil {
		t.Fatal(err)
	}
	rawExec(t, s, "UPDATE kept_texts SET sealed = (SELECT sealed FROM kept_texts WHERE hash = 'hmac-sha256:aa') WHERE hash = 'hmac-sha256:bb'")
	if _, err := s.Kept(ctx, "hmac-sha256:bb"); !errors.Is(err, crypto.ErrAuthFailed) {
		t.Errorf("Kept of a text moved from another hash: %v, want ErrAuthFailed", err)
	}
}

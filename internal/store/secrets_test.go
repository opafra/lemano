// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/opafra/lemano/internal/crypto"
)

func TestSecrets(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	value := []byte("Pl41ntext-secret-value")

	replaced, err := s.PutSecret(ctx, "lab/pw", value)
	if err != nil || replaced {
		t.Fatalf("PutSecret: replaced %v, %v", replaced, err)
	}
	got, err := s.Secret(ctx, "lab/pw")
	if err != nil || !bytes.Equal(got, value) {
		t.Fatalf("Secret = %q, %v", got, err)
	}
	replaced, err = s.PutSecret(ctx, "lab/pw", []byte("second"))
	if err != nil || !replaced {
		t.Fatalf("PutSecret again: replaced %v, %v", replaced, err)
	}
	if got, _ := s.Secret(ctx, "lab/pw"); string(got) != "second" {
		t.Errorf("after replacing: %q", got)
	}
	if _, err := s.PutSecret(ctx, "lab/key", value); err != nil {
		t.Fatal(err)
	}

	list, err := s.Secrets(ctx)
	if err != nil || len(list) != 2 || list[0].Name != "lab/key" || list[1].Name != "lab/pw" {
		t.Fatalf("Secrets = %+v, %v", list, err)
	}
	if !list[1].UpdatedAt.After(list[1].CreatedAt) && !list[1].UpdatedAt.Equal(list[1].CreatedAt) {
		t.Errorf("times %+v", list[1])
	}

	if _, err := s.Secret(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing secret: %v", err)
	}
	if err := s.DeleteSecret(ctx, "lab/key"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSecret(ctx, "lab/key"); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleting twice: %v", err)
	}
	if _, err := s.PutSecret(ctx, "x", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("an empty value: %v", err)
	}

	// The value is nowhere in the store's files, the write-ahead log
	// included.
	if _, err := s.PutSecret(ctx, "lab/scan", value); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(s.Path()))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(s.Path()), e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, value) {
			t.Errorf("%s holds the plaintext", e.Name())
		}
	}
}

// TestSecretMovedToAnotherName checks that a sealed value copied into
// another secret's row fails to open: the name is authenticated.
func TestSecretMovedToAnotherName(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	if _, err := s.PutSecret(ctx, "a", []byte("value-of-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutSecret(ctx, "b", []byte("value-of-b")); err != nil {
		t.Fatal(err)
	}
	rawExec(t, s, "UPDATE secrets SET sealed = (SELECT sealed FROM secrets WHERE name = 'a') WHERE name = 'b'")
	if _, err := s.Secret(ctx, "b"); !errors.Is(err, crypto.ErrAuthFailed) {
		t.Errorf("Secret of a value moved from another name: %v, want ErrAuthFailed", err)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"errors"
	"testing"
)

func TestSealLabelled(t *testing.T) {
	r := testKeyring(t, testKey(1), nil)
	value := []byte("hunter2-value")
	sealed, err := r.SealLabelled("secret/a", value)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, value) {
		t.Error("the sealed bytes hold the plaintext")
	}
	if h := r.Hash(value); bytes.Contains(sealed, h[:]) {
		t.Error("the sealed bytes hold the value's keyed hash")
	}
	got, err := r.OpenLabelled("secret/a", sealed)
	if err != nil || !bytes.Equal(got, value) {
		t.Fatalf("OpenLabelled = %q, %v", got, err)
	}
	// Bound to its label: the same bytes under another label fail.
	if _, err := r.OpenLabelled("secret/b", sealed); !errors.Is(err, ErrAuthFailed) {
		t.Errorf("OpenLabelled under another label: %v, want ErrAuthFailed", err)
	}
	// A blob's identifier is not a label.
	if _, err := r.Open(r.Hash(value), sealed); !errors.Is(err, ErrAuthFailed) {
		t.Errorf("Open as a blob: %v, want ErrAuthFailed", err)
	}
	// Another store's keys cannot open it.
	other := testKeyring(t, testKey(2), nil)
	if _, err := other.OpenLabelled("secret/a", sealed); !errors.Is(err, ErrWrongKey) {
		t.Errorf("OpenLabelled with another key: %v, want ErrWrongKey", err)
	}
	again, err := r.SealLabelled("secret/a", value)
	if err != nil || bytes.Equal(again, sealed) {
		t.Errorf("sealing twice gave the same bytes (%v): nonces and data keys must be fresh", err)
	}
}

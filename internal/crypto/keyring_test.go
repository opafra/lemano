// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// staticProvider returns a fixed key and metadata, standing in for any
// provider. If wantMeta is set, it fails unless handed that metadata.
type staticProvider struct {
	key      []byte
	meta     []byte
	err      error
	wantMeta []byte
}

func (p staticProvider) Provide(_ context.Context, meta []byte) ([]byte, []byte, error) {
	if p.err != nil {
		return nil, nil, p.err
	}
	if p.wantMeta != nil && len(meta) != 0 && !bytes.Equal(meta, p.wantMeta) {
		return nil, nil, fmt.Errorf("%w: unexpected metadata %q", ErrInvalidMetadata, meta)
	}
	return bytes.Clone(p.key), bytes.Clone(p.meta), nil
}

func newTestKeyring(t *testing.T, p KeyProvider) *Keyring {
	t.Helper()
	r, err := NewKeyring(context.Background(), p)
	if err != nil {
		t.Fatalf("NewKeyring: %v", err)
	}
	return r
}

func openTestKeyring(t *testing.T, sealed []byte, primary, fallback KeyProvider) *Keyring {
	t.Helper()
	r, err := OpenKeyring(context.Background(), sealed, primary, fallback)
	if err != nil {
		t.Fatalf("OpenKeyring: %v", err)
	}
	return r
}

func mustSeal(t *testing.T, r *Keyring, content string) (KeyedHash, []byte) {
	t.Helper()
	id, sealed, err := r.Seal([]byte(content))
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}
	return id, sealed
}

func mustOpen(t *testing.T, r *Keyring, id KeyedHash, sealed []byte, want string) {
	t.Helper()
	got, err := r.Open(id, sealed)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if string(got) != want {
		t.Errorf("Open = %q, want %q", got, want)
	}
}

func TestNewAndOpenKeyring(t *testing.T) {
	provider := staticProvider{key: testKey(1), meta: []byte(`{"m":1}`), wantMeta: []byte(`{"m":1}`)}
	created := newTestKeyring(t, provider)
	id, sealed := mustSeal(t, created, "content")

	opened := openTestKeyring(t, created.Sealed(), provider, nil)
	if opened.Resealed() {
		t.Error("Resealed is true without a fallback")
	}
	if !bytes.Equal(opened.Sealed(), created.Sealed()) {
		t.Error("opening changed the sealed store keys")
	}
	if opened.KeyID() != created.KeyID() {
		t.Errorf("KeyID = %s after reopening, want %s", opened.KeyID(), created.KeyID())
	}
	if !opened.Hash([]byte("x")).Equal(created.Hash([]byte("x"))) {
		t.Error("keyed hashes changed after reopening")
	}
	mustOpen(t, opened, id, sealed, "content")

	// Store keys are random: the same provider key gives another store.
	other := newTestKeyring(t, provider)
	if other.KeyID() == created.KeyID() || other.Hash([]byte("x")).Equal(created.Hash([]byte("x"))) {
		t.Error("two stores created under one provider key share store keys")
	}
}

func TestNewKeyringErrors(t *testing.T) {
	providerErr := errors.New("provider unavailable")
	tests := []struct {
		name     string
		provider KeyProvider
		wantErr  error
	}{
		{"provider error", staticProvider{err: providerErr}, providerErr},
		{"short provider key", staticProvider{key: make([]byte, 16)}, ErrInvalidKey},
		{"long provider key", staticProvider{key: make([]byte, 33)}, ErrInvalidKey},
		{"oversized metadata", staticProvider{key: testKey(1), meta: make([]byte, maxProviderMetaSize+1)}, ErrInvalidMetadata},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewKeyring(context.Background(), tt.provider); !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
		})
	}
	if _, err := NewKeyring(context.Background(), nil); err == nil {
		t.Error("NewKeyring with no provider succeeded")
	}
}

func TestOpenKeyringWrongProviderKey(t *testing.T) {
	r := newTestKeyring(t, staticProvider{key: testKey(1)})
	got, err := OpenKeyring(context.Background(), r.Sealed(), staticProvider{key: testKey(2)}, nil)
	if !errors.Is(err, ErrWrongKey) {
		t.Errorf("err = %v, want ErrWrongKey", err)
	}
	if got != nil {
		t.Error("a keyring was returned with the error")
	}
}

// TestResealKeepsBlobsAndHashes changes the provider key: only the sealed
// store keys change, and existing blobs and keyed hashes stay valid.
func TestResealKeepsBlobsAndHashes(t *testing.T) {
	ctx := context.Background()
	oldProvider := staticProvider{key: testKey(1)}
	newProvider := staticProvider{key: testKey(2)}
	r := newTestKeyring(t, oldProvider)
	id, sealed := mustSeal(t, r, "sealed before the change")
	hashBefore := r.Hash([]byte("x"))

	resealed, err := r.Reseal(ctx, newProvider)
	if err != nil {
		t.Fatalf("Reseal: %v", err)
	}
	if bytes.Equal(resealed.Sealed(), r.Sealed()) {
		t.Error("Reseal did not change the sealed store keys")
	}
	reopened := openTestKeyring(t, resealed.Sealed(), newProvider, nil)
	mustOpen(t, reopened, id, sealed, "sealed before the change")
	if !reopened.Hash([]byte("x")).Equal(hashBefore) {
		t.Error("a provider key change changed the keyed hashes")
	}
	if reopened.KeyID() != r.KeyID() {
		t.Error("a provider key change changed the wrapping key")
	}
	if _, err := OpenKeyring(ctx, resealed.Sealed(), oldProvider, nil); !errors.Is(err, ErrWrongKey) {
		t.Errorf("old provider key after Reseal: err = %v, want ErrWrongKey", err)
	}
}

// TestOpenKeyringFallback follows a provider key change made by
// configuration: the store keys open through the fallback and are sealed
// again under the primary.
func TestOpenKeyringFallback(t *testing.T) {
	ctx := context.Background()
	oldProvider := staticProvider{key: testKey(1), meta: []byte("old")}
	newProvider := staticProvider{key: testKey(2), meta: []byte("new")}
	r := newTestKeyring(t, oldProvider)
	id, sealed := mustSeal(t, r, "content")

	viaFallback := openTestKeyring(t, r.Sealed(), newProvider, oldProvider)
	if !viaFallback.Resealed() {
		t.Error("Resealed is false after opening through the fallback")
	}
	mustOpen(t, viaFallback, id, sealed, "content")
	if !viaFallback.Hash([]byte("x")).Equal(r.Hash([]byte("x"))) {
		t.Error("keyed hashes changed")
	}
	s, err := parseStoreKeys(viaFallback.Sealed())
	if err != nil {
		t.Fatal(err)
	}
	if string(s.meta) != "new" {
		t.Errorf("resealed store keys carry metadata %q, want the primary's", s.meta)
	}

	primaryOnly := openTestKeyring(t, viaFallback.Sealed(), newProvider, nil)
	mustOpen(t, primaryOnly, id, sealed, "content")

	notNeeded := openTestKeyring(t, r.Sealed(), oldProvider, newProvider)
	if notNeeded.Resealed() {
		t.Error("Resealed is true although the primary opened the store keys")
	}

	stranger := staticProvider{key: testKey(3)}
	_, err = OpenKeyring(ctx, r.Sealed(), stranger, staticProvider{key: testKey(4)})
	if !errors.Is(err, ErrWrongKey) {
		t.Errorf("neither key matches: err = %v, want ErrWrongKey", err)
	}
	providerErr := errors.New("provider unavailable")
	_, err = OpenKeyring(ctx, r.Sealed(), staticProvider{err: providerErr}, stranger)
	if !errors.Is(err, providerErr) || !errors.Is(err, ErrWrongKey) {
		t.Errorf("err = %v, want both the primary's and the fallback's errors", err)
	}
}

// TestOpenKeyringFallbackAcrossProviderTypes moves a store between a
// passphrase and a key file in both directions.
func TestOpenKeyringFallbackAcrossProviderTypes(t *testing.T) {
	ctx := context.Background()
	passphrase := fastPassphraseProvider(t, testPassphrase)
	keyFile := testKeyFile(t)

	tests := []struct {
		name     string
		from, to KeyProvider
	}{
		{"passphrase to key file", passphrase, keyFile},
		{"key file to passphrase", keyFile, passphrase},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestKeyring(t, tt.from)
			id, sealed := mustSeal(t, r, "content")
			moved, err := OpenKeyring(ctx, r.Sealed(), tt.to, tt.from)
			if err != nil {
				t.Fatalf("OpenKeyring through the fallback: %v", err)
			}
			if !moved.Resealed() {
				t.Error("Resealed is false")
			}
			reopened := openTestKeyring(t, moved.Sealed(), tt.to, nil)
			mustOpen(t, reopened, id, sealed, "content")
		})
	}
}

// TestRotateWrappingKey replaces the wrapping key: old blobs open until
// rewrapped, new blobs use the new key, and keyed hashes never change.
func TestRotateWrappingKey(t *testing.T) {
	provider := staticProvider{key: testKey(1)}
	r := newTestKeyring(t, provider)
	oldID, oldSealed := mustSeal(t, r, "sealed before")
	untouchedID, untouched := mustSeal(t, r, "never rewrapped")

	rotated, err := r.RotateWrappingKey()
	if err != nil {
		t.Fatalf("RotateWrappingKey: %v", err)
	}
	if rotated.KeyID() == r.KeyID() {
		t.Error("KeyID did not change")
	}
	if !rotated.Hash([]byte("x")).Equal(r.Hash([]byte("x"))) {
		t.Error("rotating the wrapping key changed the keyed hashes")
	}
	rotated = openTestKeyring(t, rotated.Sealed(), provider, nil)
	mustOpen(t, rotated, oldID, oldSealed, "sealed before")

	newID, newSealed := mustSeal(t, rotated, "sealed after")
	if got := hex.EncodeToString(newSealed[offKeyID:offKeyNonce]); got != rotated.KeyID() {
		t.Errorf("new blob names key %s, want %s", got, rotated.KeyID())
	}
	if _, err := r.Open(newID, newSealed); !errors.Is(err, ErrWrongKey) {
		t.Errorf("old keyring opening a new blob: err = %v, want ErrWrongKey", err)
	}

	rewrapped, err := rotated.Rewrap(oldID, oldSealed)
	if err != nil {
		t.Fatalf("Rewrap: %v", err)
	}
	if !bytes.Equal(rewrapped[headerSize:], oldSealed[headerSize:]) {
		t.Error("Rewrap changed the content ciphertext; it should only re-wrap the data key")
	}

	retired, err := rotated.RetireWrappingKeys()
	if err != nil {
		t.Fatalf("RetireWrappingKeys: %v", err)
	}
	retired = openTestKeyring(t, retired.Sealed(), provider, nil)
	mustOpen(t, retired, oldID, rewrapped, "sealed before")
	mustOpen(t, retired, newID, newSealed, "sealed after")
	if _, err := retired.Open(untouchedID, untouched); !errors.Is(err, ErrWrongKey) {
		t.Errorf("blob left under a retired key: err = %v, want ErrWrongKey", err)
	}
	if !retired.Hash([]byte("x")).Equal(r.Hash([]byte("x"))) {
		t.Error("keyed hashes changed across the rotation")
	}
}

func TestRotateWrappingKeyLimit(t *testing.T) {
	r := newTestKeyring(t, staticProvider{key: testKey(1)})
	var err error
	for range maxWrapKeys - 1 {
		if r, err = r.RotateWrappingKey(); err != nil {
			t.Fatalf("RotateWrappingKey: %v", err)
		}
	}
	if _, err := r.RotateWrappingKey(); err == nil {
		t.Errorf("rotation past %d wrapping keys succeeded", maxWrapKeys)
	}
	reopened := openTestKeyring(t, r.Sealed(), staticProvider{key: testKey(1)}, nil)
	if got := len(reopened.keys.wrap); got != maxWrapKeys {
		t.Errorf("reopened keyring holds %d wrapping keys, want %d", got, maxWrapKeys)
	}
}

func TestRewrapRejectsDamage(t *testing.T) {
	r := testKeyring(t, testKey(2), testKey(1))
	old := testKeyring(t, testKey(1), nil)
	id, sealed := mustSeal(t, old, "content")
	damaged := bytes.Clone(sealed)
	damaged[len(damaged)-1] ^= 0x01
	if _, err := r.Rewrap(id, damaged); !errors.Is(err, ErrAuthFailed) {
		t.Errorf("Rewrap damaged content: err = %v, want ErrAuthFailed", err)
	}
	if _, err := r.Rewrap(id, sealed[:10]); !errors.Is(err, ErrTruncated) {
		t.Errorf("Rewrap truncated blob: err = %v, want ErrTruncated", err)
	}
	stranger := testKeyring(t, testKey(3), nil)
	if _, err := stranger.Rewrap(id, sealed); !errors.Is(err, ErrWrongKey) {
		t.Errorf("Rewrap with no matching key: err = %v, want ErrWrongKey", err)
	}
}

func TestSameWrappingKeyTwice(t *testing.T) {
	r := testKeyring(t, testKey(1), testKey(1))
	id, sealed := mustSeal(t, r, "content")
	mustOpen(t, r, id, sealed, "content")
}

func TestStoreKeysLayout(t *testing.T) {
	meta := []byte(`{"m":1}`)
	r := newTestKeyring(t, staticProvider{key: testKey(1), meta: meta})
	sealed := r.Sealed()
	// 3 header bytes, 7 metadata bytes, a 12-byte nonce, two 32-byte keys
	// and a 16-byte tag.
	if len(sealed) != 3+7+12+64+16 {
		t.Errorf("sealed store keys are %d bytes, want 102; the format changed", len(sealed))
	}
	if sealed[0] != storeKeysVersion1 || sealed[1] != 0 || sealed[2] != 7 {
		t.Errorf("header = % x, want 01 00 07", sealed[:3])
	}
	if !bytes.Equal(sealed[3:10], meta) {
		t.Errorf("metadata bytes = %q, want %q", sealed[3:10], meta)
	}
	for _, k := range [][]byte{r.keys.hash, r.keys.wrap[0].key, r.sealKey} {
		if bytes.Contains(sealed, k) {
			t.Error("sealed store keys contain a key in the clear")
		}
	}
}

// TestStoreKeysTampered flips one bit at every position of sealed store
// keys and cuts them at every length; each must fail to open.
func TestStoreKeysTampered(t *testing.T) {
	provider := staticProvider{key: testKey(1), meta: []byte("meta")}
	sealed := newTestKeyring(t, provider).Sealed()
	expected := []error{ErrUnsupportedVersion, ErrTruncated, ErrMalformed, ErrWrongKey}
	check := func(t *testing.T, b []byte) {
		t.Helper()
		r, err := OpenKeyring(context.Background(), b, provider, nil)
		if r != nil || err == nil {
			t.Fatal("altered store keys opened")
		}
		for _, e := range expected {
			if errors.Is(err, e) {
				return
			}
		}
		t.Errorf("err = %v, want one of %v", err, expected)
	}
	for i := range sealed {
		tampered := bytes.Clone(sealed)
		tampered[i] ^= 0x01
		t.Run(fmt.Sprintf("byte %d", i), func(t *testing.T) { check(t, tampered) })
	}
	for n := range len(sealed) {
		t.Run(fmt.Sprintf("first %d bytes", n), func(t *testing.T) { check(t, sealed[:n]) })
	}
	t.Run("extra byte", func(t *testing.T) { check(t, append(bytes.Clone(sealed), 0)) })
}

func TestDerivedValues(t *testing.T) {
	providerKey := testKey(7)
	sealKey, err := sealingKey(providerKey)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(sealKey, providerKey) || len(sealKey) != KeySize {
		t.Error("the sealing key is not a distinct 32-byte key")
	}
	again, err := sealingKey(providerKey)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, sealKey) {
		t.Error("sealing key derivation is not deterministic")
	}
	if _, err := sealingKey(make([]byte, 31)); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("short provider key: err = %v, want ErrInvalidKey", err)
	}

	wk1, err := newWrapKey(testKey(1))
	if err != nil {
		t.Fatal(err)
	}
	wk1again, err := newWrapKey(testKey(1))
	if err != nil {
		t.Fatal(err)
	}
	wk2, err := newWrapKey(testKey(2))
	if err != nil {
		t.Fatal(err)
	}
	if wk1.id != wk1again.id || wk1.id == wk2.id {
		t.Error("key IDs are not deterministic and distinct")
	}
	if bytes.Equal(wk1.id[:], wk1.key[:keyIDSize]) {
		t.Error("key ID repeats the key")
	}
	if _, err := newWrapKey(make([]byte, 16)); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("short wrapping key: err = %v, want ErrInvalidKey", err)
	}
}

// TestDeriveKeyRFC5869 runs RFC 5869 test case 3 (SHA-256, no salt, no
// info) through the HKDF wrapper.
func TestDeriveKeyRFC5869(t *testing.T) {
	ikm := bytes.Repeat([]byte{0x0b}, 22)
	want := "8da4e775a563c18f715f802a063c5a31b8a11f5c5ee1879ec3454e5f3c738d2d9d201395faa4b61a96c8"
	got, err := deriveKey(ikm, "", 42)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(got) != want {
		t.Errorf("deriveKey = %x, want %s", got, want)
	}
}

func TestKeyID(t *testing.T) {
	r1 := testKeyring(t, testKey(1), nil)
	r2 := testKeyring(t, testKey(2), testKey(1))
	if len(r1.KeyID()) != 2*keyIDSize {
		t.Errorf("KeyID = %q, want %d hex digits", r1.KeyID(), 2*keyIDSize)
	}
	if r1.KeyID() == r2.KeyID() {
		t.Error("KeyID names an old wrapping key, want the current one")
	}
}

// TestNoSecretsInFormatting prints key-holding values with every common
// verb and checks that no key material appears.
func TestNoSecretsInFormatting(t *testing.T) {
	r, err := newTestKeyring(t, staticProvider{key: testKey(9)}).RotateWrappingKey()
	if err != nil {
		t.Fatal(err)
	}
	passphrase := "correct horse battery staple"
	p, err := NewPassphraseProvider(passphrase)
	if err != nil {
		t.Fatal(err)
	}
	keys := [][]byte{r.keys.hash, r.sealKey, testKey(9)}
	for _, wk := range r.keys.wrap {
		keys = append(keys, wk.key)
	}
	var secrets []string
	for _, k := range keys {
		secrets = append(secrets, string(k), hex.EncodeToString(k), fmt.Sprintf("%v", k), fmt.Sprintf("%#v", k))
	}
	secrets = append(secrets, passphrase, hex.EncodeToString([]byte(passphrase)))

	values := map[string]any{
		"keyring":            r,
		"keyring value":      *r,
		"wrapping key":       r.keys.wrap[0],
		"passphrase":         p,
		"passphrase value":   *p,
		"keyring in a slice": []any{r, p},
	}
	for name, v := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%x", "%X", "%q", "%d"} {
			out := fmt.Sprintf(verb, v)
			for _, s := range secrets {
				if strings.Contains(out, s) {
					t.Errorf("%s printed with %s shows key material: %q", name, verb, out)
				}
			}
		}
	}
}

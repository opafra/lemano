// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package crypto

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const testPassphrase = "a long enough test passphrase"

// fastIterations keeps tests quick. Only tests can lower the count: the
// field is unexported and NewPassphraseProvider always sets the default.
const fastIterations = 1000

func fastPassphraseProvider(t *testing.T, passphrase string) *PassphraseProvider {
	t.Helper()
	p, err := NewPassphraseProvider(passphrase)
	if err != nil {
		t.Fatalf("NewPassphraseProvider: %v", err)
	}
	p.iterations = fastIterations
	p.minIterations = fastIterations
	return p
}

func TestNewPassphraseProviderLength(t *testing.T) {
	tests := []struct {
		name       string
		passphrase string
		wantErr    error
	}{
		{"empty", "", ErrShortPassphrase},
		{"15 characters", strings.Repeat("a", 15), ErrShortPassphrase},
		// 30 bytes, but only 15 characters.
		{"15 two-byte characters", strings.Repeat("é", 15), ErrShortPassphrase},
		{"16 characters", strings.Repeat("a", 16), nil},
		{"16 two-byte characters", strings.Repeat("é", 16), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewPassphraseProvider(tt.passphrase)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("err = %v, want %v", err, tt.wantErr)
			}
			if err != nil && tt.passphrase != "" && strings.Contains(err.Error(), tt.passphrase) {
				t.Error("error message contains the passphrase")
			}
		})
	}
}

// TestPassphraseDefaults asserts the PBKDF2 parameters, running one
// derivation at the full iteration count.
func TestPassphraseDefaults(t *testing.T) {
	if PBKDF2Iterations != 600_000 || PBKDF2SaltSize != 32 || MinPassphraseLength != 16 || KeySize != 32 {
		t.Fatalf("parameters changed: %d iterations, %d-byte salt, %d characters, %d-byte key",
			PBKDF2Iterations, PBKDF2SaltSize, MinPassphraseLength, KeySize)
	}
	p, err := NewPassphraseProvider(testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	if p.iterations != 600_000 || p.minIterations != 600_000 {
		t.Errorf("provider uses %d iterations and accepts %d, want 600000 for both", p.iterations, p.minIterations)
	}
	key, meta, err := p.Provide(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != 32 {
		t.Errorf("key is %d bytes, want 32", len(key))
	}
	var m map[string]any
	if err := json.Unmarshal(meta, &m); err != nil {
		t.Fatalf("metadata is not JSON: %v", err)
	}
	if m["kdf"] != "pbkdf2-sha512" || m["iterations"] != float64(600_000) || len(m) != 3 {
		t.Errorf("metadata = %s, want kdf pbkdf2-sha512 and 600000 iterations", meta)
	}
	parsed, err := p.parseMeta(meta)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Salt) != 32 {
		t.Errorf("salt is %d bytes, want 32", len(parsed.Salt))
	}
	want, err := pbkdf2Key(testPassphrase, parsed.Salt, 600_000)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key, want) {
		t.Error("key differs from PBKDF2-HMAC-SHA-512 with the recorded parameters")
	}
}

func TestPassphraseProvide(t *testing.T) {
	ctx := context.Background()
	p := fastPassphraseProvider(t, testPassphrase)

	key1, meta, err := p.Provide(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	key2, meta2, err := p.Provide(ctx, meta)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key1, key2) {
		t.Error("same passphrase and metadata gave different keys")
	}
	if !bytes.Equal(meta, meta2) {
		t.Errorf("metadata changed from %s to %s on reuse", meta, meta2)
	}
	key3, meta3, err := p.Provide(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(meta, meta3) || bytes.Equal(key1, key3) {
		t.Error("two first uses gave the same salt or key")
	}
	if bytes.Contains(meta, []byte(testPassphrase)) {
		t.Error("metadata contains the passphrase")
	}

	other := fastPassphraseProvider(t, "another long passphrase here")
	otherKey, _, err := other.Provide(ctx, meta)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(key1, otherKey) {
		t.Error("two passphrases gave the same key")
	}
}

// TestWrongPassphrase checks the whole path: the store keys open with the
// right passphrase and the stored salt, and the wrong passphrase is
// reported as a wrong key before any blob is touched.
func TestWrongPassphrase(t *testing.T) {
	ctx := context.Background()
	right := newTestKeyring(t, fastPassphraseProvider(t, testPassphrase))
	id, sealed := mustSeal(t, right, "content")

	reopened := openTestKeyring(t, right.Sealed(), fastPassphraseProvider(t, testPassphrase), nil)
	if reopened.KeyID() != right.KeyID() {
		t.Error("same passphrase gave another key ID")
	}
	mustOpen(t, reopened, id, sealed, "content")

	_, err := OpenKeyring(ctx, right.Sealed(), fastPassphraseProvider(t, "the wrong passphrase, long"), nil)
	if !errors.Is(err, ErrWrongKey) {
		t.Errorf("OpenKeyring with the wrong passphrase: err = %v, want ErrWrongKey", err)
	}
	if err != nil && strings.Contains(err.Error(), "the wrong passphrase") {
		t.Error("error message contains the passphrase")
	}
}

// TestPassphraseChange changes the passphrase: the store keys are sealed
// again under a new salt, blobs stay as they are and keyed hashes do not
// change.
func TestPassphraseChange(t *testing.T) {
	ctx := context.Background()
	oldPass := fastPassphraseProvider(t, testPassphrase)
	newPass := fastPassphraseProvider(t, "a brand new long passphrase")
	r := newTestKeyring(t, oldPass)
	id, sealed := mustSeal(t, r, "content")
	sealedCopy := bytes.Clone(sealed)

	changed, err := r.Reseal(ctx, newPass)
	if err != nil {
		t.Fatalf("Reseal: %v", err)
	}
	oldMeta, err := parseStoreKeys(r.Sealed())
	if err != nil {
		t.Fatal(err)
	}
	newMeta, err := parseStoreKeys(changed.Sealed())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(oldMeta.meta, newMeta.meta) {
		t.Error("the new passphrase reuses the old salt")
	}

	reopened := openTestKeyring(t, changed.Sealed(), newPass, nil)
	mustOpen(t, reopened, id, sealed, "content")
	if !bytes.Equal(sealed, sealedCopy) {
		t.Error("the blob changed")
	}
	if !reopened.Hash([]byte("content")).Equal(id) {
		t.Error("the keyed hash changed with the passphrase")
	}
	if _, err := OpenKeyring(ctx, changed.Sealed(), oldPass, nil); !errors.Is(err, ErrWrongKey) {
		t.Errorf("old passphrase after the change: err = %v, want ErrWrongKey", err)
	}
}

func TestPassphraseMetadataValidation(t *testing.T) {
	p, err := NewPassphraseProvider(testPassphrase)
	if err != nil {
		t.Fatal(err)
	}
	salt := `"` + strings.Repeat("A", 43) + `="` // 32 bytes in base64
	tests := []struct {
		name string
		meta string
	}{
		{"not JSON", `not json`},
		{"array", `[]`},
		{"unknown kdf", `{"kdf":"scrypt","iterations":600000,"salt":` + salt + `}`},
		{"too few iterations", `{"kdf":"pbkdf2-sha512","iterations":599999,"salt":` + salt + `}`},
		{"too many iterations", `{"kdf":"pbkdf2-sha512","iterations":10000001,"salt":` + salt + `}`},
		{"short salt", `{"kdf":"pbkdf2-sha512","iterations":600000,"salt":"AAAA"}`},
		{"missing salt", `{"kdf":"pbkdf2-sha512","iterations":600000}`},
		{"unknown field", `{"kdf":"pbkdf2-sha512","iterations":600000,"salt":` + salt + `,"x":1}`},
		{"trailing data", `{"kdf":"pbkdf2-sha512","iterations":600000,"salt":` + salt + `} {}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Each case is rejected before any key derivation runs.
			_, _, err := p.Provide(context.Background(), []byte(tt.meta))
			if !errors.Is(err, ErrInvalidMetadata) {
				t.Errorf("err = %v, want ErrInvalidMetadata", err)
			}
		})
	}
}

func TestProvideCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := fastPassphraseProvider(t, testPassphrase)
	if _, _, err := p.Provide(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("passphrase provider: err = %v, want context.Canceled", err)
	}
	if _, _, err := (KeyFileProvider{Path: t.TempDir()}).Provide(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("key file provider: err = %v, want context.Canceled", err)
	}
}

// TestPBKDF2KnownAnswer runs a Wycheproof PBKDF2-HMAC-SHA-512 vector with a
// 32-byte output (pbkdf2_hmacsha512_test.json) through the wrapper.
func TestPBKDF2KnownAnswer(t *testing.T) {
	password, err := hex.DecodeString("523249584467597a5a4271363970667a4a714e744b7761545a4544494676766b6a6253417167566e456a6b456b454557504e69383653626a6e376b725764394d67")
	if err != nil {
		t.Fatal(err)
	}
	salt, err := hex.DecodeString("d26b99043c8ba3a4")
	if err != nil {
		t.Fatal(err)
	}
	want := "983adc3df73cffc0649a9c9682498c6bacbe91980e809d0cf002200d913b2b73"
	got, err := pbkdf2Key(string(password), salt, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if hex.EncodeToString(got) != want {
		t.Errorf("pbkdf2Key = %x, want %s", got, want)
	}
}

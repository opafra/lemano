// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/store"
)

func TestInitCreatesStoreAndKeyOnce(t *testing.T) {
	dir := t.TempDir()
	keys := KeyOptions{KeyPath: filepath.Join(dir, "config", "lemano", "key")}
	storePath := filepath.Join(dir, "data", "lemano", "lemano.db")

	resp, err := Init(t.Context(), storePath, keys)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if !resp.KeyCreated || resp.KeyPath != keys.KeyPath || resp.StorePath != storePath {
		t.Errorf("response = %+v", resp)
	}
	info, err := os.Stat(keys.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("key file mode = %04o, want 0600", info.Mode().Perm())
	}
	key, err := os.ReadFile(keys.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(key, []byte("LEMANO-KEY-1")) {
		t.Errorf("key file does not hold a Lemano key")
	}

	_, err = Init(t.Context(), storePath, keys)
	if !errors.Is(err, store.ErrStoreExists) || APIError(err).Reason != v1alpha1.ReasonAlreadyExists {
		t.Errorf("second Init: err = %v, want ErrStoreExists", err)
	}
	again, err := os.ReadFile(keys.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key, again) {
		t.Error("second Init changed the key file")
	}

	// A second store sealed by the same key uses it and leaves it alone.
	other := filepath.Join(dir, "other.db")
	resp, err = Init(t.Context(), other, keys)
	if err != nil || resp.KeyCreated {
		t.Errorf("Init with an existing key: %+v, %v", resp, err)
	}
	st, err := OpenStore(t.Context(), other, keys)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestInitWithPassphraseCreatesNoKeyFile(t *testing.T) {
	dir := t.TempDir()
	keys := KeyOptions{KeyPath: filepath.Join(dir, "key"), Passphrase: "correct horse battery staple"}
	storePath := filepath.Join(dir, "lemano.db")
	resp, err := Init(t.Context(), storePath, keys)
	if err != nil {
		t.Fatal(err)
	}
	if resp.KeyPath != "" || resp.KeyCreated {
		t.Errorf("response = %+v, want no key file", resp)
	}
	if _, err := os.Stat(keys.KeyPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a key file was created: %v", err)
	}
	_, err = OpenStore(t.Context(), storePath, KeyOptions{Passphrase: "a different passphrase!"})
	if !errors.Is(err, crypto.ErrWrongKey) || APIError(err).Reason != v1alpha1.ReasonKey {
		t.Errorf("wrong passphrase: err = %v, want ErrWrongKey", err)
	}
	_, err = Init(t.Context(), filepath.Join(dir, "short.db"), KeyOptions{Passphrase: "short"})
	if !errors.Is(err, crypto.ErrShortPassphrase) {
		t.Errorf("short passphrase: err = %v", err)
	}
}

func TestVersion(t *testing.T) {
	v := Version("v0.1.0")
	if v.Engine != "v0.1.0" || v.Wire != 1 || v.StoreSchema < 1 || v.GenerationFormat != 1 || v.Go == "" || v.Script == "" {
		t.Errorf("Version = %+v", v)
	}
	if Version("").Engine != "dev" {
		t.Error("an empty version is not dev")
	}
}

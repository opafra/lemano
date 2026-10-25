// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"os"
	"strings"
	"testing"
)

// TestInit is acceptance item 1: init creates the store and a key file with
// mode 0600, and a second init refuses to replace either.
func TestInit(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	r := e.expect(0, "init")
	if !strings.Contains(r.Stdout, "unrecoverable") {
		t.Errorf("init must warn that the store is unrecoverable without its key; stdout:\n%s", r.Stdout)
	}

	info, err := os.Stat(e.keyPath())
	if err != nil {
		t.Fatalf("no key file at %s: %v", e.keyPath(), err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("key file mode = %o, want 600", perm)
	}
	key := readFile(t, e.keyPath())
	if !strings.HasPrefix(strings.TrimSpace(key), "LEMANO-KEY-") {
		t.Errorf("the key file does not start with LEMANO-KEY-")
	}
	if info, err := os.Stat(e.storePath()); err != nil {
		t.Errorf("no store at %s: %v", e.storePath(), err)
	} else if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("store mode = %o, want 600", perm)
	}

	// A second init refuses, and leaves the key and the store as they were.
	store := readFile(t, e.storePath())
	again := e.expect(1, "init")
	if !strings.Contains(again.Stderr, "already exists") {
		t.Errorf("second init: stderr should say the store already exists:\n%s", again.Stderr)
	}
	if got := readFile(t, e.keyPath()); got != key {
		t.Errorf("a refused init changed the key file")
	}
	if got := readFile(t, e.storePath()); got != store {
		t.Errorf("a refused init changed the store")
	}
}

// TestInitWithPassphrase seals the store with a passphrase: no key file is
// written, and the store opens only with the passphrase.
func TestInitWithPassphrase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	passphrase := randomHex(t, 16) // 32 characters; the minimum is 16
	e.setenv("LEMANO_PASSPHRASE", passphrase)

	r := e.expect(0, "init")
	if strings.Contains(r.output(), passphrase) {
		t.Errorf("init printed the passphrase")
	}
	if _, err := os.Stat(e.keyPath()); err == nil {
		t.Errorf("init wrote a key file although the store is sealed by a passphrase")
	}
	e.expect(0, "get", "targets")

	// The same store, without the passphrase or with another one, is
	// refused.
	plain := newEnv(t)
	plain.dataHome = e.dataHome
	plain.expect(1, "get", "targets")
	wrong := newEnv(t)
	wrong.dataHome = e.dataHome
	wrong.setenv("LEMANO_PASSPHRASE", randomHex(t, 16))
	wrong.expect(1, "get", "targets")
}

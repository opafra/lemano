// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// accountKinds are the kinds that read accounts and their access.
var accountKinds = []string{"User", "Group", "SshAuthorizedKey", "SudoRule"}

// cryptPrefix matches the start of a password hash in crypt(3)'s modular
// form: MD5, bcrypt, SHA-256, SHA-512, yescrypt, gost-yescrypt, scrypt.
var cryptPrefix = regexp.MustCompile(`\$(1|2[abxy]?|5|6|7|y|gy)\$`)

// cryptHash matches a whole password hash in crypt(3)'s modular form: a
// prefix followed by the salt and hash characters. The store holds
// encrypted content, whose random bytes contain a short prefix by chance,
// so the store is searched for the whole shape only.
var cryptHash = regexp.MustCompile(`\$(1|2[abxy]?|5|6|7|y|gy)\$[./A-Za-z0-9$]{20,}`)

// TestAccountKinds reads every lab host and checks the account kinds:
// read with objects where the pass runs as root, the lab's own account,
// key and sudo rule among the objects, and never a password hash in the
// output or the store (acceptance item 6 of L1.1). On the host declared
// to run without root, what needs root is skipped (needs root) and the
// pass stays complete (acceptance item 9).
func TestAccountKinds(t *testing.T) {
	t.Parallel()
	fingerprint := labKeyFingerprint(t)
	forEachHost(t, func(t *testing.T, h labHost) {
		e := newEnv(t)
		e.initStore()
		e.addHost(h)
		code := 0
		if h.partialWithoutSudo() {
			code = 7
		}
		res := e.discover(code, h.name, "--accept-new-host-key")
		cov := res.Coverage
		if cov == nil {
			t.Fatalf("discover: no coverage in %+v", res)
		}
		if len(cov.KindsFailed) != 0 {
			t.Errorf("coverage = %+v, want no failed kind", cov)
		}
		if h.hasSudo() {
			for _, k := range accountKinds {
				if !slices.Contains(cov.KindsRead, k) || cov.Objects[k] == 0 {
					t.Errorf("coverage = %+v, want %s read with objects", cov, k)
				}
			}
			// The lab's own account, its group, its key and its sudo rule.
			// Identities are recorded in the store as object keys.
			store := readStore(t, e)
			for _, id := range []string{
				`"User/lemano"`, `"User/root"`, `"Group/lemano"`, `"Group/root"`,
				`"SshAuthorizedKey/lemano/` + fingerprint + `"`, `"SudoRule//etc/sudoers.d/lemano"`,
			} {
				if !strings.Contains(store, id) {
					t.Errorf("the store has no object %s", id)
				}
			}
		} else if h.privilege == "user" {
			for _, k := range []string{"User", "Group"} {
				if !slices.Contains(cov.KindsRead, k) || cov.Objects[k] == 0 {
					t.Errorf("coverage = %+v, want %s read without root", cov, k)
				}
			}
			for _, k := range []string{"SshAuthorizedKey", "SudoRule"} {
				if !slices.Contains(cov.KindsSkipped, k) {
					t.Errorf("coverage = %+v, want %s skipped (needs root)", cov, k)
				}
			}
			if !hasGap(res.Errors, "User", "/etc/shadow") {
				t.Errorf("errors = %+v, want User /etc/shadow: permission denied, expected", res.Errors)
			}
			if !onlyExpected(res.Errors) {
				t.Errorf("errors = %+v, want only expected gaps", res.Errors)
			}
		}
		if again := e.discover(code, h.name); again.Result != "unchanged" && again.Result != "partial" {
			t.Errorf("second discover: result = %q, objects = %+v; want unchanged", again.Result, again.Objects)
		}
		if m := cryptPrefix.FindString(e.allOutput()); m != "" {
			t.Errorf("the output holds %q, the start of a password hash", m)
		}
		if m := cryptHash.FindString(readStore(t, e)); m != "" {
			t.Errorf("the store holds %q, a password hash", m)
		}
	})
}

// hasGap reports whether errs holds an expected "permission denied" for
// kind and scope.
func hasGap(errs []passError, kind, scope string) bool {
	for _, pe := range errs {
		if pe.Kind == kind && pe.Scope == scope && pe.Expected && strings.Contains(pe.Message, "permission denied") {
			return true
		}
	}
	return false
}

// readStore returns the bytes of the store and its write-ahead log, as
// text.
func readStore(t *testing.T, e *env) string {
	t.Helper()
	var b strings.Builder
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(e.storePath() + suffix) //nolint:gosec // the store the test's own run wrote
		if err != nil {
			if suffix != "" && os.IsNotExist(err) {
				continue
			}
			t.Fatalf("read the store: %v", err)
		}
		b.Write(data)
	}
	return b.String()
}

// labKeyFingerprint returns the SHA-256 fingerprint, in OpenSSH's form, of
// the lab's public key, which every lab host authorises for lemano.
func labKeyFingerprint(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(stateDir(t), "id_ed25519.pub"))
	if err != nil {
		t.Fatalf("read the lab's public key: %v", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		t.Fatalf("the lab's public key is not a public key line")
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		t.Fatalf("the lab's public key is not base64: %v", err)
	}
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

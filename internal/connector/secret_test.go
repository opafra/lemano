// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestSecretNeverPrints(t *testing.T) {
	s := NewSecret([]byte("hunter2-xyz"))
	b, err := json.Marshal(struct{ P *Secret }{s})
	if err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{
		fmt.Sprint(s), fmt.Sprintf("%v %s %q %x %+v %#v %d", s, s, s, s, s, s, s),
		fmt.Sprintf("%v", struct{ P *Secret }{s}), string(b), fmt.Errorf("wrap: %w", fmt.Errorf("%v", s)).Error(),
	} {
		if strings.Contains(out, "hunter2") || !strings.Contains(out, "(secret)") {
			t.Errorf("printed %q", out)
		}
	}
	raw := s.Bytes()
	s.Wipe()
	for _, c := range raw {
		if c != 0 {
			t.Fatal("Wipe left the password in memory")
		}
	}
	if s.Bytes() != nil {
		t.Error("Bytes after Wipe")
	}
}

func TestParseSecretRef(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want SecretRef
		ok   bool
	}{
		{"prompt", SecretRef{Kind: SecretPrompt}, true},
		{"env:LAB_PW", SecretRef{Kind: SecretEnv, Value: "LAB_PW"}, true},
		{"file:/run/pw", SecretRef{Kind: SecretFile, Value: "/run/pw"}, true},
		{"hunter2", SecretRef{}, false},
		{"env:1BAD", SecretRef{}, false},
		{"file:", SecretRef{}, false},
		{"secret://lab/pw", SecretRef{Kind: SecretStored, Value: "lab/pw"}, true},
		{"secret://Lab/PW", SecretRef{Kind: SecretStored, Value: "Lab/PW"}, true},
		{"secret://../x", SecretRef{}, false},
		{"secret://a b", SecretRef{}, false},
		{"secret://", SecretRef{}, false},
		{"vault://kv/web-01?field=pw", SecretRef{Kind: SecretExternal, Scheme: "vault", Value: "vault://kv/web-01?field=pw"}, true},
		{"ansible://web-01", SecretRef{Kind: SecretExternal, Scheme: "ansible", Value: "ansible://web-01"}, true},
		{"a1://x", SecretRef{Kind: SecretExternal, Scheme: "a1", Value: "a1://x"}, true},
		{"Vault://x", SecretRef{}, false},
		{"my-tool://x", SecretRef{}, false},
		{"://x", SecretRef{}, false},
		{"vault://", SecretRef{}, false},
		{"vault://a\x01b", SecretRef{}, false},
		{"prompt://x", SecretRef{}, false},
	} {
		got, err := ParseSecretRef(tc.in)
		if (err == nil) != tc.ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseSecretRef(%q) = %+v, %v", tc.in, got, err)
		}
		if err != nil && tc.in == "hunter2" && strings.Contains(err.Error(), tc.in) {
			t.Errorf("error %q repeats the input", err)
		}
	}
}

func TestPasswords(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "pw")
	if err := os.WriteFile(good, []byte("file-pw\nsecond line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(dir, "open")
	if err := os.WriteFile(open, []byte("file-pw\n"), 0o644); err != nil { //nolint:gosec // a file others can read, on purpose
		t.Fatal(err)
	}
	env := func(k string) (string, bool) { return map[string]string{"PW": "env-pw"}[k], k == "PW" }
	prompted := 0
	p := NewPasswords(func(_ context.Context, label string) ([]byte, error) {
		prompted++
		if !strings.Contains(label, "ops@web") {
			t.Errorf("label %q", label)
		}
		return []byte("typed-pw"), nil
	}, env)
	for _, tc := range []struct {
		ref, want, err string
	}{
		{"env:PW", "env-pw", ""},
		{"env:NOPE", "", "not set"},
		{"file:" + good, "file-pw", ""},
		{"prompt", "typed-pw", ""},
	} {
		ref, err := ParseSecretRef(tc.ref)
		if err != nil {
			t.Fatal(err)
		}
		s, err := p.Password(t.Context(), PasswordRequest{Ref: ref, Purpose: PurposeLogin, Target: "web", User: "ops", Address: "h:22"})
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: error = %v", tc.ref, err)
			}
			continue
		}
		if err != nil || string(s.Bytes()) != tc.want {
			t.Errorf("%s: got %v, %v", tc.ref, s, err)
		}
	}
	if runtime.GOOS != "windows" {
		ref, _ := ParseSecretRef("file:" + open)
		if _, err := p.Password(t.Context(), PasswordRequest{Ref: ref, Purpose: PurposeSudo}); err == nil || !strings.Contains(err.Error(), "too open") {
			t.Errorf("a password file others can read: error = %v", err)
		}
	}
	if prompted != 1 {
		t.Errorf("prompted %d times", prompted)
	}
}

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
		{"ansible://web-01", SecretRef{Kind: SecretAnsible, Value: "web-01"}, true},
		{"ansible://Web_01.eu", SecretRef{Kind: SecretAnsible, Value: "Web_01.eu"}, true},
		{"ansible://web?inventory=hosts.yml", SecretRef{Kind: SecretAnsible, Value: "web", Inventories: []string{"hosts.yml"}}, true},
		{"ansible://web?inventory=a/b.yml&inventory=%2Fetc%2Fhosts%20x", SecretRef{Kind: SecretAnsible, Value: "web", Inventories: []string{"a/b.yml", "/etc/hosts x"}}, true},
		{"ansible://web?inventory=a%2Bb%26c%3Dd%25", SecretRef{Kind: SecretAnsible, Value: "web", Inventories: []string{"a+b&c=d%"}}, true},
		{"ansible://web?config=ansible.cfg&inventory=h", SecretRef{Kind: SecretAnsible, Value: "web", Config: "ansible.cfg", Inventories: []string{"h"}}, true},
		{"ansible://web?inventory=h&config=%2Fa%2Fb%20c.cfg", SecretRef{Kind: SecretAnsible, Value: "web", Config: "/a/b c.cfg", Inventories: []string{"h"}}, true},
		{"ansible://web?config=a&config=b", SecretRef{}, false},
		{"ansible://web?config=", SecretRef{}, false},
		{"ansible://web?config=~/ansible.cfg", SecretRef{}, false},
		{"ansible://", SecretRef{}, false},
		{"ansible://a:b", SecretRef{}, false},
		{"ansible://a,b", SecretRef{}, false},
		{"ansible://a*", SecretRef{}, false},
		{"ansible://web?", SecretRef{}, false},
		{"ansible://web?inventory=", SecretRef{}, false},
		{"ansible://web?inv=x", SecretRef{}, false},
		{"ansible://web?inventory=x&", SecretRef{}, false},
		{"ansible://web?inventory=%zz", SecretRef{}, false},
		{"ansible://web?inventory=%2", SecretRef{}, false},
		{"ansible://web?inventory=%0A", SecretRef{}, false},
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

func TestAnsibleRefRoundTrip(t *testing.T) {
	for _, inv := range [][]string{
		nil,
		{"hosts.yml"},
		{"../inventories/prod/hosts.yml", "/abs/dir"},
		{"a b", "x&y=z", "100%", "a+b", "é", "web,db,", "~/inv", "a#b?c"},
	} {
		for _, cfg := range []string{"", "../ansible/ansible.cfg", "/etc/ansible/a b&c.cfg"} {
			in := SecretRef{Kind: SecretAnsible, Value: "Web_01.eu", Inventories: inv, Config: cfg}
			out, err := ParseSecretRef(in.String())
			if err != nil || !reflect.DeepEqual(out, in) {
				t.Errorf("%q parsed as %+v, %v; want %+v", in.String(), out, err, in)
			}
		}
		in := SecretRef{Kind: SecretAnsible, Value: "Web_01.eu", Inventories: inv}
		if strings.ContainsAny(strings.TrimPrefix(in.String(), "ansible://"), " #\t\n") {
			t.Errorf("%q has a character that needed encoding", in.String())
		}
	}
}

func TestPrefetchGroupsRequestsThatNameTheSameSource(t *testing.T) {
	p := NewPasswords(nil, nil)
	var batches [][]PasswordPurpose
	p.RegisterBatch(SecretAnsible, func(_ context.Context, reqs []PasswordRequest) []PasswordResult {
		var purposes []PasswordPurpose
		out := make([]PasswordResult, len(reqs))
		for i, r := range reqs {
			purposes = append(purposes, r.Purpose)
			out[i].Secret = NewSecret([]byte(string(r.Purpose) + "-of-" + r.Ref.Value))
		}
		batches = append(batches, purposes)
		return out
	})
	ans := func(host string, inv ...string) SecretRef {
		return SecretRef{Kind: SecretAnsible, Value: host, Inventories: inv}
	}
	res := p.Prefetch(t.Context(), []PasswordRequest{
		{Ref: ans("web", "a"), Purpose: PurposeLogin},
		{Ref: SecretRef{Kind: SecretEnv, Value: "X"}, Purpose: PurposeSudo},
	})
	if len(batches) != 1 || !res[0].Done || string(res[0].Secret.Bytes()) != "login-of-web" || res[1].Done || res[1].Secret != nil {
		t.Errorf("one ansible request, one env request: batches %v, results %+v", batches, res)
	}

	batches = nil
	res = p.Prefetch(t.Context(), []PasswordRequest{
		{Ref: ans("web", "a"), Purpose: PurposeLogin},
		{Ref: ans("web", "a"), Purpose: PurposeSudo},
	})
	if len(batches) != 1 || len(batches[0]) != 2 || string(res[0].Secret.Bytes()) != "login-of-web" || string(res[1].Secret.Bytes()) != "sudo-of-web" {
		t.Errorf("the same host and inventory: batches %v, results %+v", batches, res)
	}

	for name, other := range map[string]SecretRef{
		"another host":      ans("db", "a"),
		"another inventory": ans("web", "b"),
		"another config":    {Kind: SecretAnsible, Value: "web", Inventories: []string{"a"}, Config: "c.cfg"},
	} {
		batches = nil
		p.Prefetch(t.Context(), []PasswordRequest{{Ref: ans("web", "a"), Purpose: PurposeLogin}, {Ref: other, Purpose: PurposeSudo}})
		if len(batches) != 2 {
			t.Errorf("%s: %d batches, want 2", name, len(batches))
		}
	}
}

func TestAnsibleRefErrorsDoNotRepeatTheInput(t *testing.T) {
	for _, in := range []string{"ansible://p4ss:w0rd", "ansible://h?inventory=%zzp4ss", "ansible://h?p4ss=x"} {
		_, err := ParseSecretRef(in)
		if err == nil || strings.Contains(err.Error(), "p4ss") {
			t.Errorf("ParseSecretRef(%q) error = %v", in, err)
		}
	}
}

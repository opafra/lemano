// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"context"
	"strings"
	"testing"
)

func external(ref string) SecretRef {
	scheme, _, _ := strings.Cut(ref, "://")
	return SecretRef{Kind: SecretExternal, Scheme: scheme, Value: ref}
}

func TestExternalRefRoundTrips(t *testing.T) {
	for _, in := range []string{"ansible://Web_01.eu?inventory=a%20b&config=c", "vault://kv/x", "a1://é"} {
		r, err := ParseSecretRef(in)
		if err != nil || r.String() != in {
			t.Errorf("%q parsed as %+v, %v", in, r, err)
		}
	}
}

func TestExternalRefErrorsDoNotRepeatTheInput(t *testing.T) {
	for _, in := range []string{"prompt://p4ssw0rd", "vault://\x01p4ssw0rd", "x://\x01p4ssw0rd", "not a ref p4ssw0rd"} {
		_, err := ParseSecretRef(in)
		if err == nil || strings.Contains(err.Error(), "p4ssw0rd") {
			t.Errorf("ParseSecretRef(%.20q) error = %v", in, err)
		}
	}
}

func TestPrefetchGroupsRequestsThatNameTheSameSource(t *testing.T) {
	p := NewPasswords(nil, nil)
	var batches [][]PasswordPurpose
	p.RegisterBatch(SecretExternal, func(_ context.Context, reqs []PasswordRequest) []PasswordResult {
		var purposes []PasswordPurpose
		out := make([]PasswordResult, len(reqs))
		for i, r := range reqs {
			purposes = append(purposes, r.Purpose)
			out[i].Secret = NewSecret([]byte(string(r.Purpose) + "-of-" + r.Ref.Value))
		}
		batches = append(batches, purposes)
		return out
	})
	res := p.Prefetch(t.Context(), []PasswordRequest{
		{Ref: external("ansible://web"), Purpose: PurposeLogin},
		{Ref: SecretRef{Kind: SecretEnv, Value: "X"}, Purpose: PurposeSudo},
	})
	if len(batches) != 1 || !res[0].Done || string(res[0].Secret.Bytes()) != "login-of-ansible://web" || res[1].Done || res[1].Secret != nil {
		t.Errorf("one external request, one env request: batches %v, results %+v", batches, res)
	}

	batches = nil
	res = p.Prefetch(t.Context(), []PasswordRequest{
		{Ref: external("ansible://web"), Purpose: PurposeLogin, Dir: "/d"},
		{Ref: external("ansible://web"), Purpose: PurposeSudo, Dir: "/d"},
	})
	if len(batches) != 1 || len(batches[0]) != 2 || string(res[1].Secret.Bytes()) != "sudo-of-ansible://web" {
		t.Errorf("the same reference: batches %v, results %+v", batches, res)
	}

	for name, other := range map[string]PasswordRequest{
		"another reference": {Ref: external("ansible://db"), Purpose: PurposeSudo, Dir: "/d"},
		"another scheme":    {Ref: external("vault://web"), Purpose: PurposeSudo, Dir: "/d"},
		"another folder":    {Ref: external("ansible://web"), Purpose: PurposeSudo, Dir: "/e"},
	} {
		batches = nil
		p.Prefetch(t.Context(), []PasswordRequest{{Ref: external("ansible://web"), Purpose: PurposeLogin, Dir: "/d"}, other})
		if len(batches) != 2 {
			t.Errorf("%s: %d batches, want 2", name, len(batches))
		}
	}
}

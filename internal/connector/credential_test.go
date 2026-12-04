// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"strings"
	"testing"
)

func TestParseCredential(t *testing.T) {
	tests := []struct {
		ref     string
		want    Credential
		wantErr bool
	}{
		{ref: "", want: Credential{Kind: CredentialAgent}},
		{ref: "agent", want: Credential{Kind: CredentialAgent}},
		{ref: "file:/home/user/.ssh/lemano", want: Credential{Kind: CredentialFile, Value: "/home/user/.ssh/lemano"}},
		{ref: "file:~/.ssh/id_ed25519", want: Credential{Kind: CredentialFile, Value: "~/.ssh/id_ed25519"}},
		{ref: "env:LEMANO_SSH_KEY", want: Credential{Kind: CredentialEnv, Value: "LEMANO_SSH_KEY"}},
		{ref: "env:_K1", want: Credential{Kind: CredentialEnv, Value: "_K1"}},
		{ref: "secret://ssh/lemano", want: Credential{Kind: CredentialSecret, Value: "ssh/lemano"}},
		{ref: "secret://vault/kv/ops@prod/key-1.pem", want: Credential{Kind: CredentialSecret, Value: "vault/kv/ops@prod/key-1.pem"}},
		{ref: "file:", wantErr: true},
		{ref: "file:/a\nb", wantErr: true},
		{ref: "env:", wantErr: true},
		{ref: "env:1KEY", wantErr: true},
		{ref: "env:KEY-NAME", wantErr: true},
		{ref: "secret://", wantErr: true},
		{ref: "secret://ssh//lemano", wantErr: true},
		{ref: "secret://ssh/../root", wantErr: true},
		{ref: "secret://ssh/lemano?version=2", wantErr: true},
		{ref: "secret:ssh/lemano", wantErr: true},
		{ref: "Agent", wantErr: true},
		{ref: "password", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			got, err := ParseCredential(tt.ref)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseCredential(%q) = %+v, want an error", tt.ref, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseCredential(%q): %v", tt.ref, err)
			}
			if got != tt.want {
				t.Errorf("ParseCredential(%q) = %+v, want %+v", tt.ref, got, tt.want)
			}
			if tt.ref != "" && got.String() != tt.ref {
				t.Errorf("String() = %q, want %q", got.String(), tt.ref)
			}
		})
	}
}

// A secret pasted where a reference belongs must not come back in the error.
func TestParseCredentialDoesNotEchoInput(t *testing.T) {
	for _, ref := range []string{
		"-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\n-----END OPENSSH PRIVATE KEY-----",
		"hunter2-correct-horse",
		"env:hunter2 correct horse",
		"secret://ssh/hunter2 correct horse",
	} {
		_, err := ParseCredential(ref)
		if err == nil {
			t.Fatalf("ParseCredential accepted a malformed reference")
		}
		if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "b3BlbnNzaC1rZXktdjEA") {
			t.Errorf("error repeats the input: %v", err)
		}
	}
}

func FuzzParseCredential(f *testing.F) {
	for _, seed := range []string{"", "agent", "file:/k", "env:K", "secret://a/b", "secret://", "file:\x00", "env:1"} {
		f.Add(seed)
	}
	// Every error is one of a few fixed messages, so none can carry the
	// input.
	messages := map[string]bool{}
	for _, bad := range []string{"x", "file:", "env:", "secret://", "secret://a//b", "secret://a b"} {
		_, err := ParseCredential(bad)
		if err == nil {
			f.Fatalf("ParseCredential(%q) succeeded", bad)
		}
		messages[err.Error()] = true
	}
	f.Fuzz(func(t *testing.T, ref string) {
		c, err := ParseCredential(ref)
		if err != nil {
			if !messages[err.Error()] {
				t.Errorf("ParseCredential(%q): unexpected message %q", ref, err)
			}
			return
		}
		// A parsed reference prints back to something that parses to the
		// same credential.
		again, err := ParseCredential(c.String())
		if err != nil || again != c {
			t.Errorf("round trip of %q: got %+v, %v; want %+v", ref, again, err, c)
		}
	})
}

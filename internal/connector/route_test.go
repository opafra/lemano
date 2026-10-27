// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestParseProxyJump(t *testing.T) {
	tests := []struct {
		in      string
		want    []Hop
		wantErr string
	}{
		{in: "", want: nil},
		{in: "none", want: nil},
		{in: "bastion", want: []Hop{{Name: "bastion", Host: "bastion"}}},
		{in: "ops@bastion:2200, gw", want: []Hop{
			{Name: "ops@bastion:2200", Host: "bastion", Port: 2200, User: "ops"},
			{Name: "gw", Host: "gw"},
		}},
		{in: "ssh://u@h", want: []Hop{{Name: "u@h", Host: "h", User: "u"}}},
		{in: "[2001:db8::1]:22", want: []Hop{{Name: "[2001:db8::1]:22", Host: "2001:db8::1", Port: 22}}},
		{in: "2001:db8::1", want: []Hop{{Name: "2001:db8::1", Host: "2001:db8::1"}}},
		{in: "-oProxyCommand=x", wantErr: "starting with '-'"},
		{in: "a,,b", wantErr: "empty jump host"},
		{in: "@h", wantErr: "empty user"},
		{in: "h:0", wantErr: "invalid port"},
		{in: "h:99999", wantErr: "invalid port"},
		{in: "h;rm", wantErr: "contains"},
		{in: "[::1", wantErr: "unclosed"},
		{in: strings.Repeat("h,", MaxJumps) + "h", wantErr: "at most"},
	}
	for _, tt := range tests {
		got, err := ParseProxyJump(tt.in)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ParseProxyJump(%q) error = %v, want one containing %q", tt.in, err, tt.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseProxyJump(%q): %v", tt.in, err)
			continue
		}
		if diff := cmp.Diff(tt.want, got, cmpopts.EquateEmpty()); diff != "" {
			t.Errorf("ParseProxyJump(%q) (-want +got):\n%s", tt.in, diff)
		}
	}
}

func TestHopDefaults(t *testing.T) {
	h := Hop{Host: "Bastion.Example"}
	if h.Address() != "bastion.example:22" || h.Login() != LocalUser() || LocalUser() == "" {
		t.Errorf("Address, Login = %q, %q", h.Address(), h.Login())
	}
}

func TestValidateRoute(t *testing.T) {
	base := Target{Name: "t", Host: "h"}
	for _, tc := range []struct {
		name string
		mod  func(*Target)
		ok   bool
	}{
		{"plain", func(*Target) {}, true},
		{"proxy jump", func(t *Target) { t.ProxyJump = "a,b" }, true},
		{"proxy command", func(t *Target) { t.ProxyCommand = "nc %h %p" }, true},
		{"proxy command none with jump", func(t *Target) { t.ProxyCommand, t.ProxyJump = "none", "a" }, true},
		{"both", func(t *Target) { t.ProxyCommand, t.ProxyJump = "nc %h %p", "a" }, false},
		{"command with resolved jumps", func(t *Target) { t.ProxyCommand, t.Jumps = "nc", []Hop{{Host: "a"}} }, false},
		{"command on the first hop", func(t *Target) { t.Jumps = []Hop{{Host: "a", ProxyCommand: "nc"}, {Host: "b"}} }, true},
		{"command on a later hop", func(t *Target) { t.Jumps = []Hop{{Host: "a"}, {Host: "b", ProxyCommand: "nc"}} }, false},
		{"bad hop", func(t *Target) { t.Jumps = []Hop{{Host: "-x"}} }, false},
		{"bad identity file", func(t *Target) { t.IdentityFiles = []string{"a\nb"} }, false},
	} {
		tgt := base
		tc.mod(&tgt)
		if err := tgt.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: Validate() = %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}

func TestEscapeDiagnostic(t *testing.T) {
	tests := []struct{ in, want string }{
		{"plain error\n", "plain error"},
		{"two\nlines", "two | lines"},
		{"red \x1b[31mtext", `red \x1b[31mtext`},
		{"bad \xff byte", `bad \xff byte`},
		{`back\slash`, `back\\slash`},
		{"héllo", "héllo"},
		{strings.Repeat("a", MaxDiagnostic+10), strings.Repeat("a", MaxDiagnostic) + "..."},
		{strings.Repeat("a", MaxDiagnostic-1) + "é", strings.Repeat("a", MaxDiagnostic-1) + "..."},
	}
	for _, tt := range tests {
		if got := EscapeDiagnostic([]byte(tt.in)); got != tt.want {
			t.Errorf("EscapeDiagnostic(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestProxyCommandErrorHidesCommand(t *testing.T) {
	e := &ProxyCommandError{Address: "h:22", ExitStatus: 2, Stderr: "refused"}
	if got := e.Error(); got != "proxy command for h:22 exited with status 2; stderr: refused" {
		t.Errorf("Error() = %q", got)
	}
	e = &ProxyCommandError{Address: "h:22", ExitStatus: -1}
	if got := e.Error(); !strings.Contains(got, "killed by a signal") || !strings.Contains(got, "no output") {
		t.Errorf("Error() = %q", got)
	}
}

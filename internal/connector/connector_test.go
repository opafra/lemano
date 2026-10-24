// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestTargetValidate(t *testing.T) {
	tests := []struct {
		name    string
		target  Target
		wantErr string
	}{
		{name: "host name", target: Target{Name: "web", Host: "web-07.example.com"}},
		{name: "ipv4", target: Target{Name: "web", Host: "10.0.4.17", Port: 2222}},
		{name: "ipv6", target: Target{Name: "web", Host: "2001:db8::17"}},
		{name: "underscore", target: Target{Name: "web", Host: "web_07.lan", User: "ops", Credential: "env:K"}},
		{name: "empty host", target: Target{Name: "web"}, wantErr: "host is empty"},
		// Characters that would add patterns or fields to a known_hosts line.
		{name: "comma", target: Target{Name: "web", Host: "a.example,*"}, wantErr: "contains"},
		{name: "space", target: Target{Name: "web", Host: "a b"}, wantErr: "contains"},
		{name: "newline", target: Target{Name: "web", Host: "a\nb"}, wantErr: "contains"},
		{name: "wildcard", target: Target{Name: "web", Host: "*"}, wantErr: "contains"},
		{name: "brackets", target: Target{Name: "web", Host: "[a]:22"}, wantErr: "contains"},
		{name: "leading dash", target: Target{Name: "web", Host: "-oProxyCommand=x"}, wantErr: "starting with '-'"},
		{name: "empty label", target: Target{Name: "web", Host: "a..b"}, wantErr: "empty label"},
		{name: "port", target: Target{Name: "web", Host: "a", Port: 70000}, wantErr: "out of range"},
		{name: "user", target: Target{Name: "web", Host: "a", User: "ops\nroot"}, wantErr: "whitespace"},
		{name: "credential", target: Target{Name: "web", Host: "a", Credential: "nope"}, wantErr: "credential reference"},
		{name: "timeout", target: Target{Name: "web", Host: "a", Timeouts: Timeouts{Command: -time.Second}}, wantErr: "negative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.target.Validate()
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("Validate() = %v, want nil", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("Validate() = %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestTargetAddressAndLogin(t *testing.T) {
	tests := []struct {
		target    Target
		wantAddr  string
		wantLogin string
	}{
		{Target{Host: "Web-07.Example.com"}, "web-07.example.com:22", "lemano"},
		{Target{Host: "10.0.0.1", Port: 2222, User: "root"}, "10.0.0.1:2222", "root"},
		{Target{Host: "2001:db8::1"}, "[2001:db8::1]:22", "lemano"},
	}
	for _, tt := range tests {
		if got := tt.target.Address(); got != tt.wantAddr {
			t.Errorf("Address() = %q, want %q", got, tt.wantAddr)
		}
		if got := tt.target.Login(); got != tt.wantLogin {
			t.Errorf("Login() = %q, want %q", got, tt.wantLogin)
		}
	}
}

func TestTimeoutsWithDefaults(t *testing.T) {
	got := Timeouts{Command: 5 * time.Second}.WithDefaults()
	want := Timeouts{Connect: 10 * time.Second, Command: 5 * time.Second, Pass: 10 * time.Minute}
	if got != want {
		t.Errorf("WithDefaults() = %+v, want %+v", got, want)
	}
}

func TestErrorClasses(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		is    []error
		isNot []error
	}{
		{
			name:  "unknown host key",
			err:   &UnknownHostKeyError{Address: "a:22"},
			is:    []error{ErrHostKeyUnknown},
			isNot: []error{ErrHostKeyChanged, ErrUnreachable},
		},
		{
			name:  "changed host key",
			err:   &ChangedHostKeyError{Address: "a:22"},
			is:    []error{ErrHostKeyChanged},
			isNot: []error{ErrHostKeyUnknown},
		},
		{
			name: "auth",
			err:  &AuthError{Address: "a:22", Err: errors.New("denied")},
			is:   []error{ErrAuth},
		},
		{
			name: "credential",
			err:  &CredentialError{Reason: "missing"},
			is:   []error{ErrCredential},
		},
		{
			name:  "unreachable",
			err:   &UnreachableError{Address: "a:22", Err: errors.New("refused")},
			is:    []error{ErrUnreachable},
			isNot: []error{ErrTimeout},
		},
		{
			name: "connect timeout",
			err:  &TimeoutError{Phase: PhaseConnect, Limit: time.Second},
			is:   []error{ErrTimeout, ErrUnreachable, context.DeadlineExceeded},
		},
		{
			name:  "command timeout",
			err:   &TimeoutError{Phase: PhaseCommand, Limit: time.Second},
			is:    []error{ErrTimeout, context.DeadlineExceeded},
			isNot: []error{ErrUnreachable},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wrapped := errors.Join(errors.New("context"), tt.err)
			for _, target := range tt.is {
				if !errors.Is(wrapped, target) {
					t.Errorf("errors.Is(%v, %v) = false, want true", tt.err, target)
				}
			}
			for _, target := range tt.isNot {
				if errors.Is(wrapped, target) {
					t.Errorf("errors.Is(%v, %v) = true, want false", tt.err, target)
				}
			}
		})
	}
}

func TestChangedHostKeyErrorNamesBothKeys(t *testing.T) {
	err := &ChangedHostKeyError{
		Address:    "web:22",
		Pinned:     []HostKey{{Type: "ssh-ed25519", Fingerprint: "SHA256:old"}},
		Presented:  HostKey{Type: "ssh-ed25519", Fingerprint: "SHA256:new"},
		KnownHosts: "/tmp/kh",
	}
	msg := err.Error()
	for _, want := range []string{"SHA256:old", "SHA256:new", "web:22"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
}

func TestWithTimeoutCause(t *testing.T) {
	ctx, cancel := WithTimeout(context.Background(), PhaseCommand, time.Millisecond)
	defer cancel()
	<-ctx.Done()
	var te *TimeoutError
	if !errors.As(context.Cause(ctx), &te) || te.Phase != PhaseCommand {
		t.Fatalf("Cause = %v, want a command TimeoutError", context.Cause(ctx))
	}

	// The caller's own cancellation is not reported as a timeout.
	parent, cancelParent := context.WithCancel(context.Background())
	ctx, cancel = WithTimeout(parent, PhaseCommand, time.Hour)
	defer cancel()
	cancelParent()
	if got := context.Cause(ctx); !errors.Is(got, context.Canceled) || errors.Is(got, ErrTimeout) {
		t.Fatalf("Cause = %v, want context.Canceled", got)
	}
}

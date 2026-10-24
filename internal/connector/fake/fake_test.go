// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package fake

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/connector"
)

var hostKey = connector.HostKey{Type: "ssh-ed25519", Fingerprint: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}

func TestReplay(t *testing.T) {
	c := New()
	c.Add("web", Host{HostKey: hostKey, Responses: []Response{
		{Stdout: []byte("H\t1\n"), Stderr: []byte("warning\n")},
		{Stdout: []byte("Z\n"), ExitStatus: 2, Privilege: connector.PrivilegeUser},
	}})
	s, err := c.Open(context.Background(), connector.Target{Name: "web", Host: "10.0.0.1"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = s.Close() }()
	if s.HostKey() != hostKey {
		t.Errorf("HostKey() = %+v", s.HostKey())
	}

	tests := []struct {
		script     string
		sudo       connector.SudoMode
		wantStdout string
		want       connector.Result
	}{
		{script: "one", wantStdout: "H\t1\n",
			want: connector.Result{Privilege: connector.PrivilegeRoot, Stderr: []byte("warning\n")}},
		{script: "two", sudo: connector.SudoNever, wantStdout: "Z\n",
			want: connector.Result{ExitStatus: 2, Privilege: connector.PrivilegeUser, Stderr: []byte{}}},
	}
	for _, tt := range tests {
		var stdout bytes.Buffer
		got, err := s.Run(context.Background(), connector.Request{Script: []byte(tt.script), Sudo: tt.sudo, Stdout: &stdout})
		if err != nil {
			t.Fatalf("Run(%s): %v", tt.script, err)
		}
		if stdout.String() != tt.wantStdout {
			t.Errorf("Run(%s) stdout = %q, want %q", tt.script, stdout.String(), tt.wantStdout)
		}
		if got.ExitStatus != tt.want.ExitStatus || got.Privilege != tt.want.Privilege || !bytes.Equal(got.Stderr, tt.want.Stderr) {
			t.Errorf("Run(%s) = %+v, want %+v", tt.script, got, tt.want)
		}
	}

	if _, err := s.Run(context.Background(), connector.Request{Script: []byte("three")}); !errors.Is(err, ErrNoResponse) {
		t.Errorf("Run past the recording = %v, want ErrNoResponse", err)
	}
	want := []Call{
		{Target: "web", Script: []byte("one"), Sudo: connector.SudoIfPermitted},
		{Target: "web", Script: []byte("two"), Sudo: connector.SudoNever},
		{Target: "web", Script: []byte("three"), Sudo: connector.SudoIfPermitted},
	}
	if got := c.Calls(); !reflect.DeepEqual(got, want) {
		t.Errorf("Calls() = %+v, want %+v", got, want)
	}
}

func TestOpenErrors(t *testing.T) {
	changed := &connector.ChangedHostKeyError{Address: "10.0.0.2:22"}
	c := New()
	c.Add("moved", Host{OpenErr: changed})
	tests := []struct {
		name string
		want error
	}{
		{name: "moved", want: connector.ErrHostKeyChanged},
		{name: "unknown", want: connector.ErrUnreachable},
	}
	for _, tt := range tests {
		_, err := c.Open(context.Background(), connector.Target{Name: tt.name, Host: "10.0.0.2"})
		if !errors.Is(err, tt.want) {
			t.Errorf("Open(%s) = %v, want %v", tt.name, err, tt.want)
		}
	}
}

func TestSudoRequired(t *testing.T) {
	c := New()
	c.Add("nosudo", Host{Responses: []Response{{Privilege: connector.PrivilegeUser}}})
	s, err := c.Open(context.Background(), connector.Target{Name: "nosudo", Host: "h"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Run(context.Background(), connector.Request{Sudo: connector.SudoRequired}); !errors.Is(err, connector.ErrSudoNotPermitted) {
		t.Errorf("Run = %v, want ErrSudoNotPermitted", err)
	}
}

func TestTimeouts(t *testing.T) {
	tests := []struct {
		name      string
		timeouts  connector.Timeouts
		responses []Response
		wantPhase connector.Phase
		// The script whose Run times out, counted from zero.
		failing int
	}{
		{name: "command", timeouts: connector.Timeouts{Command: 50 * time.Millisecond},
			responses: []Response{{Stdout: []byte("partial\n"), Delay: time.Minute}}, wantPhase: connector.PhaseCommand},
		{name: "pass", timeouts: connector.Timeouts{Command: time.Minute, Pass: 150 * time.Millisecond},
			responses: []Response{{Delay: 100 * time.Millisecond}, {Stdout: []byte("partial\n"), Delay: time.Minute}},
			wantPhase: connector.PhasePass, failing: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := New()
			c.Add("slow", Host{Responses: tt.responses})
			s, err := c.Open(context.Background(), connector.Target{Name: "slow", Host: "h", Timeouts: tt.timeouts})
			if err != nil {
				t.Fatal(err)
			}
			for i := range tt.responses {
				var stdout bytes.Buffer
				_, err := s.Run(context.Background(), connector.Request{Stdout: &stdout})
				if i < tt.failing {
					if err != nil {
						t.Fatalf("Run %d: %v", i, err)
					}
					continue
				}
				var te *connector.TimeoutError
				if !errors.As(err, &te) || te.Phase != tt.wantPhase {
					t.Fatalf("Run %d = %v, want a %s timeout", i, err, tt.wantPhase)
				}
				if stdout.String() != "partial\n" {
					t.Errorf("stdout = %q, want the output streamed before the timeout", stdout.String())
				}
			}
		})
	}
}

func TestClosedSession(t *testing.T) {
	c := New()
	c.Add("web", Host{Responses: []Response{{}}})
	s, err := c.Open(context.Background(), connector.Target{Name: "web", Host: "h"})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := s.Run(context.Background(), connector.Request{}); !errors.Is(err, ErrClosed) {
		t.Errorf("Run on a closed session = %v, want ErrClosed", err)
	}
}

func TestResponseError(t *testing.T) {
	boom := errors.New("connection reset")
	c := New()
	c.Add("web", Host{Responses: []Response{{Stdout: []byte("H\n"), Err: boom}}})
	s, err := c.Open(context.Background(), connector.Target{Name: "web", Host: "h"})
	if err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	if _, err := s.Run(context.Background(), connector.Request{Stdout: &stdout}); !errors.Is(err, boom) {
		t.Errorf("Run = %v, want the recorded error", err)
	}
	if stdout.String() != "H\n" {
		t.Errorf("stdout = %q", stdout.String())
	}
}

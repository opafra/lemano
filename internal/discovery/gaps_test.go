// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/wire"
)

func TestPermissionDenied(t *testing.T) {
	for _, tc := range []struct {
		msg  string
		want bool
	}{
		{"permission denied", true},
		{"3 parameter(s) could not be read: permission denied", true},
		{"cat: /etc/shadow: Permission denied", true},
		{"sysctl: command not found", false},
		{"stopped after 60s, the time limit per step", false},
		{"", false},
	} {
		if got := PermissionDenied(tc.msg); got != tc.want {
			t.Errorf("PermissionDenied(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}

// gapInput is objectInput for a target run without root on purpose.
func gapInput(t *testing.T) Input {
	in := objectInput(t)
	in.Privilege = PrivilegeUser
	in.GapsExpected = true
	return in
}

func TestExpectedGapsLeaveThePassComplete(t *testing.T) {
	sch := compileSchema(t)
	stream := objectStream(t, true, func(w *wire.Writer) {
		_ = w.Error(FactsKind, FactSSHPermitRootLogin, "permission denied")
		_ = w.Object("Sysctl", "vm.swappiness", "live", []byte("60"))
		_ = w.Error("Sysctl", "sysctl -a", "2 parameter(s) could not be read: permission denied")
	})
	d := buildFrom(t, stream, gapInput(t))
	if d.Result != ResultComplete {
		t.Errorf("result = %s, want complete: every error is an expected gap; errors %+v", d.Result, d.Errors)
	}
	want := []Error{
		{Kind: FactsKind, Scope: FactSSHPermitRootLogin, Message: "permission denied", Expected: true, Reason: ReasonPermissionDenied},
		{Kind: "Sysctl", Scope: "sysctl -a", Message: "2 parameter(s) could not be read: permission denied", Expected: true, Reason: ReasonPermissionDenied},
	}
	if diff := cmp.Diff(want, d.Errors); diff != "" {
		t.Errorf("errors (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(&Coverage{KindsRead: []string{"Sysctl"}, KindsFailed: []string{}}, d.Coverage); diff != "" {
		t.Errorf("coverage (-want +got):\n%s", diff)
	}
	if err := validateDocument(t, sch, d); err != nil {
		t.Errorf("a complete document with expected gaps does not match the schema: %v", err)
	}

	// The same stream from a target that expects root is partial, and its
	// errors are not marked.
	d = buildFrom(t, stream, objectInput(t))
	if d.Result != ResultPartial || d.Errors[0].Expected || d.Errors[1].Expected {
		t.Errorf("without GapsExpected: result = %s, errors = %+v; want partial, nothing expected", d.Result, d.Errors)
	}
}

func TestExpectedGapsCoverage(t *testing.T) {
	tests := []struct {
		name             string
		write            func(w *wire.Writer)
		read, fail, skip []string
		result           Result
	}{
		{
			name:  "a kind stopped for lack of privilege, no object: skipped",
			write: func(w *wire.Writer) { _ = w.Error("Sysctl", "", "permission denied") },
			read:  []string{}, fail: []string{}, skip: []string{"Sysctl"},
			result: ResultComplete,
		},
		{
			name: "a gap and objects: read",
			write: func(w *wire.Writer) {
				_ = w.Object("Sysctl", "a.b", "live", []byte("1"))
				_ = w.Error("Sysctl", "/etc/sysctl.d/x.conf", "permission denied")
			},
			read: []string{"Sysctl"}, fail: []string{},
			result: ResultComplete,
		},
		{
			name: "a gap and another error, no object: failed",
			write: func(w *wire.Writer) {
				_ = w.Error("Sysctl", "/etc/sysctl.d/x.conf", "permission denied")
				_ = w.Error("Sysctl", "sysctl -a", "sysctl -a failed")
			},
			read: []string{}, fail: []string{"Sysctl"},
			result: ResultPartial,
		},
		{
			name:  "a missing tool is not a gap: failed",
			write: func(w *wire.Writer) { _ = w.Error("Sysctl", "sysctl", "sysctl: command not found") },
			read:  []string{}, fail: []string{"Sysctl"},
			result: ResultPartial,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := buildFrom(t, objectStream(t, true, tt.write), gapInput(t))
			want := &Coverage{KindsRead: tt.read, KindsFailed: tt.fail, KindsSkipped: tt.skip}
			if diff := cmp.Diff(want, d.Coverage); diff != "" {
				t.Errorf("coverage (-want +got):\n%s", diff)
			}
			if d.Result != tt.result {
				t.Errorf("result = %s, want %s; errors %+v", d.Result, tt.result, d.Errors)
			}
		})
	}
}

func TestOnlyFactsAndKindsHaveExpectedGaps(t *testing.T) {
	stream := objectStream(t, true, func(w *wire.Writer) {
		// Neither the script nor a kind the script did not run can have an
		// expected gap: only what the pass reads on the host can.
		_ = w.Error("script", "", "permission denied")
		_ = w.Error("Package", "dpkg", "permission denied")
	})
	d := buildFrom(t, stream, gapInput(t))
	for _, e := range d.Errors {
		if e.Expected {
			t.Errorf("error %+v is marked expected", e)
		}
	}
	if d.Result != ResultPartial {
		t.Errorf("result = %s, want partial", d.Result)
	}
}

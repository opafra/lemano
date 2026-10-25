// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/wire"
)

func TestUnsupported(t *testing.T) {
	for _, tc := range []struct {
		scope, msg string
		want       bool
	}{
		{"", UnsupportedMessage, true},
		{"", "not supported on this host", true},
		{"dpkg", UnsupportedMessage, false},
		{"", "not supported on this host: no dpkg", false},
		{"", "Not supported on this host", false},
		{"", "permission denied", false},
	} {
		if got := Unsupported(tc.scope, tc.msg); got != tc.want {
			t.Errorf("Unsupported(%q, %q) = %v, want %v", tc.scope, tc.msg, got, tc.want)
		}
	}
}

func TestUnsupportedKindCoverage(t *testing.T) {
	tests := []struct {
		name                     string
		in                       func(*testing.T) Input
		write                    func(w *wire.Writer)
		read, fail, skip, unsupp []string
		result                   Result
		errors                   int
	}{
		{
			name:  "a kind that says it is not supported: unsupported, complete, no error",
			in:    objectInput,
			write: func(w *wire.Writer) { _ = w.Error("Sysctl", "", UnsupportedMessage) },
			read:  []string{}, fail: []string{}, unsupp: []string{"Sysctl"},
			result: ResultComplete,
		},
		{
			name:  "on a target run without root too",
			in:    gapInput,
			write: func(w *wire.Writer) { _ = w.Error("Sysctl", "", UnsupportedMessage) },
			read:  []string{}, fail: []string{}, unsupp: []string{"Sysctl"},
			result: ResultComplete,
		},
		{
			name: "with an expected gap and no object: unsupported wins over skipped",
			in:   gapInput,
			write: func(w *wire.Writer) {
				_ = w.Error("Sysctl", "", UnsupportedMessage)
				_ = w.Error("Sysctl", "sysctl -a", "permission denied")
			},
			read: []string{}, fail: []string{}, unsupp: []string{"Sysctl"},
			result: ResultComplete, errors: 1,
		},
		{
			name: "with an object: the step is wrong, failed",
			in:   objectInput,
			write: func(w *wire.Writer) {
				_ = w.Error("Sysctl", "", UnsupportedMessage)
				_ = w.Object("Sysctl", "vm.swappiness", "live", []byte("60"))
			},
			read: []string{}, fail: []string{"Sysctl"},
			result: ResultPartial, errors: 1,
		},
		{
			name: "with another error: failed",
			in:   objectInput,
			write: func(w *wire.Writer) {
				_ = w.Error("Sysctl", "", UnsupportedMessage)
				_ = w.Error("Sysctl", "sysctl", "sysctl: command not found")
			},
			read: []string{}, fail: []string{"Sysctl"},
			result: ResultPartial, errors: 2,
		},
		{
			name:  "another message, or a scope: an ordinary error",
			in:    objectInput,
			write: func(w *wire.Writer) { _ = w.Error("Sysctl", "sysctl", UnsupportedMessage) },
			read:  []string{}, fail: []string{"Sysctl"},
			result: ResultPartial, errors: 1,
		},
		{
			name:  "a kind the script did not run: an ordinary error",
			in:    objectInput,
			write: func(w *wire.Writer) { _ = w.Error("Package", "", UnsupportedMessage) },
			read:  []string{"Sysctl"}, fail: []string{},
			result: ResultPartial, errors: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := buildFrom(t, objectStream(t, true, tt.write), tt.in(t))
			want := &Coverage{KindsRead: tt.read, KindsFailed: tt.fail, KindsSkipped: tt.skip, KindsUnsupported: tt.unsupp}
			if diff := cmp.Diff(want, d.Coverage); diff != "" {
				t.Errorf("coverage (-want +got):\n%s", diff)
			}
			if d.Result != tt.result || len(d.Errors) != tt.errors {
				t.Errorf("result = %s with %d errors, want %s with %d; errors %+v", d.Result, len(d.Errors), tt.result, tt.errors, d.Errors)
			}
			for _, e := range d.Errors {
				if tt.unsupp != nil && Unsupported(e.Scope, e.Message) {
					t.Errorf("the statement is kept as an error: %+v", e)
				}
			}
		})
	}
}

func TestUnsupportedKindDocumentMatchesTheSchema(t *testing.T) {
	sch := compileSchema(t)
	d := buildFrom(t, objectStream(t, true, func(w *wire.Writer) {
		_ = w.Error("Sysctl", "", UnsupportedMessage)
	}), objectInput(t))
	if err := validateDocument(t, sch, d); err != nil {
		t.Errorf("a complete document with an unsupported kind does not match the schema: %v", err)
	}
}

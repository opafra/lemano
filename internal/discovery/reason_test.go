// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"testing"

	"github.com/opafra/lemano/internal/wire"
)

func TestReasonOf(t *testing.T) {
	for _, tc := range []struct {
		kind, scope, message string
		want                 string
	}{
		{"File", "/etc/app/a", "not read: a folder every user can change", ReasonUnsafeFolder},
		{"File", "/etc/app/a", "not read: a folder a group of users can change", ReasonUnsafeFolder},
		{"File", "/etc/app/a", "not read: folders of different users", ReasonUnsafeFolder},
		{"File", "/etc/app/a", "not read: the folder does not exist", ReasonVanished},
		{"File", "/etc/app/a", "no longer exists", ReasonVanished},
		{"File", "/etc/app/a", "not a regular file", ReasonNotRegular},
		{"File", "/etc/app/a", "permission denied", ReasonPermissionDenied},
		{"Sysctl", "sysctl -a", "2 parameter(s) could not be read: permission denied", ReasonPermissionDenied},
		{"File", "/etc/a", "not read: the user who can change its folder cannot read it", ReasonPermissionDenied},
		{"File", "/etc/a", "the content could not be read", ReasonUnreadable},
		{"File", "x", "not a valid path", ReasonInvalidPath},
		{"File", "x", "read failed with exit status 1", ReasonUnreadable},
		{"File", "x", "read stopped after 60s, the time limit per command", ReasonUnreadable},
		{"File", "/etc/a", "the content changed during the pass", ReasonChanged},
		{"File", "", "stopped after 60s, the time limit per step", ReasonStepFailed},
		{"File", "", "the step failed with exit status 2", ReasonStepFailed},
		{"Package", "rpm", "rpm -qa failed", ReasonStepFailed},
		{"Sysctl", "sysctl", "sysctl: command not found", ReasonStepFailed},
		{"wire", "stream", "the stream is cut", ReasonStream},
		{"script", "", "dropped output lines that are not records", ReasonStream},
		{"connector", "run", "connection lost", ReasonConnection},
		{"Group", "/etc/group", "file not found", ReasonOther},
	} {
		if got := ReasonOf(tc.kind, tc.scope, tc.message); got != tc.want {
			t.Errorf("ReasonOf(%q, %q, %q) = %q, want %q", tc.kind, tc.scope, tc.message, got, tc.want)
		}
	}
}

func TestClassify(t *testing.T) {
	unsafe := func(scope string) Error {
		return Error{Kind: "File", Scope: scope, Message: "not read: a folder every user can change"}
	}
	accept := []Accept{{Reason: ReasonUnsafeFolder, Paths: []string{"/etc/app", "/etc/x*/data"}}}
	for _, tc := range []struct {
		name   string
		e      Error
		accept []Accept
		want   bool
	}{
		{"covered file", unsafe("/etc/app/conf"), accept, true},
		{"covered by a pattern", unsafe("/etc/xy/data/a"), accept, true},
		{"another folder keeps the pass partial", unsafe("/etc/other/conf"), accept, false},
		{"a folder with the same prefix is another folder", unsafe("/etc/application/conf"), accept, false},
		{"nothing accepted", unsafe("/etc/app/conf"), nil, false},
		{"another reason on a covered path", Error{Kind: "File", Scope: "/etc/app/c", Message: "permission denied"}, accept, false},
		{"a race is accepted by default", Error{Kind: "File", Scope: "/etc/gone", Message: "no longer exists"}, nil, true},
		{"a step failure is never accepted", Error{Kind: "File", Scope: "", Message: "the step failed with exit status 2"},
			[]Accept{{Reason: ReasonStepFailed, Paths: []string{"/"}}}, false},
		{"a stream error is never accepted", Error{Kind: "wire", Scope: "/etc/app", Message: "x"},
			[]Accept{{Reason: ReasonStream, Paths: []string{"/etc/app"}}}, false},
		{"a scope that is not a path is not matched", Error{Kind: "File", Scope: "AuthorizedKeysFile", Message: "permission denied"},
			[]Accept{{Reason: ReasonPermissionDenied, Paths: []string{"/etc"}}}, false},
	} {
		e := tc.e
		Classify(&e, tc.accept)
		if e.Accepted != tc.want {
			t.Errorf("%s: Accepted = %v, want %v (reason %s)", tc.name, e.Accepted, tc.want, e.Reason)
		}
		if e.Reason == "" {
			t.Errorf("%s: no reason", tc.name)
		}
	}
	e := Error{Kind: "File", Scope: "/etc/app/c", Message: "permission denied", Expected: true}
	Classify(&e, []Accept{{Reason: ReasonPermissionDenied, Paths: []string{"/etc"}}})
	if e.Accepted || !e.Expected || e.Reason != ReasonPermissionDenied {
		t.Errorf("an expected gap is left as it is, with its reason: %+v", e)
	}
}

func TestAcceptedGapsLeaveThePassComplete(t *testing.T) {
	sch := compileSchema(t)
	stream := objectStream(t, true, func(w *wire.Writer) {
		_ = w.Object("Sysctl", "vm.swappiness", "live", []byte("60"))
		_ = w.Error("Sysctl", "/etc/app/a", "not read: a folder every user can change")
		_ = w.Error("Sysctl", "/etc/app/b", "not read: a folder every user can change")
		_ = w.Error("Sysctl", "/etc/gone", "no longer exists")
	})
	in := objectInput(t)
	in.Accept = []Accept{{Reason: ReasonUnsafeFolder, Paths: []string{"/etc/app"}}}
	d := buildFrom(t, stream, in)
	if d.Result != ResultComplete || len(d.Errors) != 3 {
		t.Fatalf("result %s, errors %+v; want complete with the three gaps listed", d.Result, d.Errors)
	}
	for _, e := range d.Errors {
		if !e.Accepted || e.Reason == "" {
			t.Errorf("error %+v: want accepted with a reason", e)
		}
	}
	if err := validateDocument(t, sch, d); err != nil {
		t.Errorf("a complete document with accepted gaps does not match the schema: %v", err)
	}

	// A path the entry does not cover makes the pass partial again, and
	// without the entry nothing but the race is accepted.
	stream = objectStream(t, true, func(w *wire.Writer) {
		_ = w.Object("Sysctl", "vm.swappiness", "live", []byte("60"))
		_ = w.Error("Sysctl", "/etc/app/a", "not read: a folder every user can change")
		_ = w.Error("Sysctl", "/etc/new/a", "not read: a folder every user can change")
	})
	if d = buildFrom(t, stream, in); d.Result != ResultPartial || Unexpected(d.Errors) != 1 {
		t.Errorf("a new folder: result %s, unexpected %d; want partial, 1", d.Result, Unexpected(d.Errors))
	}
	if d = buildFrom(t, stream, objectInput(t)); d.Result != ResultPartial || Unexpected(d.Errors) != 2 {
		t.Errorf("no entry: result %s, unexpected %d; want partial, 2", d.Result, Unexpected(d.Errors))
	}
}

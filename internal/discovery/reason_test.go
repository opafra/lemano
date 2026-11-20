// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"os"
	"path/filepath"
	"regexp"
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
		{"File", "/etc/app/a", "not read: a folder every user can change: /etc/app", ReasonUnsafeFolder},
		{"File", "/etc/app/a", "not read: folders of different users: /etc/app/sub", ReasonUnsafeFolder},
		{"File", "/etc/app/a", "not read: a folder another user can change, and setpriv, which acts as that user, is not installed: /etc/app", ReasonUnsafeFolder},
		{"File", "/etc/app/a", "not read: could not read the owner of a folder: /etc/app", ReasonOther},
		{"File", "/etc/app/a", "not read: something a new script says", ReasonOther},
		{"File", "/etc/app/a", "not read: something a new script says: /etc/app", ReasonOther},
		{"File", "/etc/app/a", "not read: the folder does not exist", ReasonVanished},
		{"File", "/etc/app/a", "no longer exists", ReasonVanished},
		{"File", "/etc/app/a", "not a regular file", ReasonNotRegular},
		{"File", "/etc/app/a", "permission denied", ReasonPermissionDenied},
		{"Sysctl", "sysctl -a", "2 parameter(s) could not be read: permission denied", ReasonPermissionDenied},
		{"Sysctl", "kernel.cad_pid", "not readable in a user namespace: owned by the host kernel", ReasonHostKernel},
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
		{"a parameter of the host's kernel is accepted by default",
			Error{Kind: "Sysctl", Scope: "kernel.cad_pid", Message: "not readable in a user namespace: owned by the host kernel"}, nil, true},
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
		_ = w.Error("Sysctl", "kernel.cad_pid", "not readable in a user namespace: owned by the host kernel")
	})
	in := objectInput(t)
	in.Accept = []Accept{{Reason: ReasonUnsafeFolder, Paths: []string{"/etc/app"}}}
	d := buildFrom(t, stream, in)
	if d.Result != ResultComplete || len(d.Errors) != 4 {
		t.Fatalf("result %s, errors %+v; want complete with the four gaps listed", d.Result, d.Errors)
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

func TestFolderOf(t *testing.T) {
	for _, tc := range []struct{ message, text, folder string }{
		{"not read: a folder every user can change: /etc/app", "not read: a folder every user can change", "/etc/app"},
		{"not read: folders of different users: /etc/a b: c/d", "not read: folders of different users", "/etc/a b: c/d"},
		{"not read: a folder every user can change", "not read: a folder every user can change", ""},
		{"permission denied: /etc/a", "permission denied: /etc/a", ""},
	} {
		text, folder := FolderOf(tc.message)
		if text != tc.text || folder != tc.folder {
			t.Errorf("FolderOf(%q) = %q, %q; want %q, %q", tc.message, text, folder, tc.text, tc.folder)
		}
	}
}

// The folder rule's messages are fixed texts in the host scripts. Every
// "not read" message a script can print must have a reason chosen on
// purpose here, so that a new message cannot become acceptable by
// default.
func TestNotReadMessagesAreClassified(t *testing.T) {
	list := []struct{ text, reason string }{
		{"the folder does not exist", ReasonVanished},
		{"a folder every user can change", ReasonUnsafeFolder},
		{"a folder a group of users can change", ReasonUnsafeFolder},
		{"folders of different users", ReasonUnsafeFolder},
		{"a folder another user can change, and setpriv, which acts as that user, is not installed", ReasonUnsafeFolder},
		{"could not read the owner of a folder", ReasonOther},
		{"the user who can change its folder cannot read it", ReasonPermissionDenied},
		{"a file that holds credentials", ReasonCredentials},
	}
	want := map[string]string{}
	for _, c := range list {
		want[c.text] = c.reason
	}
	var scripts []string
	for _, pattern := range []string{"*.sh", "../../kinds/*.sh", "../../kinds/*/*.sh", "../writestep/*.sh"} {
		m, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		scripts = append(scripts, m...)
	}
	if len(scripts) < 10 {
		t.Fatalf("found only %d host scripts: %v", len(scripts), scripts)
	}
	// A literal error message that starts with "not read: ", and the
	// assignments of the folder rule's reason (which the frame prefixes
	// with "not read: "). Field values that say "not read" are not errors.
	literal := regexp.MustCompile(`(?m)^[^#\n]*(?:lemano_e\(|lemano_emit_error|'E\t)[^\n]*"not read: ([^"$]+)"`)
	assigned := regexp.MustCompile(`lemano_fo_reason="([^"$]+)"`)
	found := map[string]bool{}
	for _, f := range scripts {
		b, err := os.ReadFile(f) //nolint:gosec // a host script of this repository
		if err != nil {
			t.Fatal(err)
		}
		for _, re := range []*regexp.Regexp{literal, assigned} {
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				text := m[1]
				found[text] = true
				reason, ok := want[text]
				if !ok {
					t.Errorf("%s: %q is a not-read message with no reason chosen in this test", f, text)
					continue
				}
				if got := ReasonOf("File", "/etc/app/a", "not read: "+text); got != reason {
					t.Errorf("%q: ReasonOf = %q, want %q", text, got, reason)
				}
			}
		}
	}
	for text := range want {
		if !found[text] {
			t.Errorf("%q is expected here but no host script prints it", text)
		}
	}
}

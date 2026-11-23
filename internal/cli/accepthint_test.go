// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func gap(scope, reason string) v1alpha1.PassError {
	return v1alpha1.PassError{Kind: "File", Scope: scope, Message: "not read", Reason: reason}
}

func TestAcceptHint(t *testing.T) {
	r := v1alpha1.DiscoverResult{Target: "web", Errors: []v1alpha1.PassError{
		gap("/etc/app/a", "unsafeFolder"), gap("/etc/app/b", "unsafeFolder"), gap("/etc/lib/c", "unsafeFolder"),
		gap("/etc/p/d", "permissionDenied"),
		{Kind: "File", Scope: "/etc/q", Reason: "unsafeFolder", Accepted: true},
		{Kind: "Sysctl", Scope: "x", Reason: "permissionDenied", Expected: true},
	}}
	var out bytes.Buffer
	printAcceptHint(&out, r)
	got := out.String()
	for _, want := range []string{
		"acceptNotRead:",
		"- reason: unsafeFolder\n          paths:\n            - /etc/app\n            - /etc/lib\n",
		"- reason: permissionDenied\n          paths:\n            - /etc/p\n",
		"makes the\npass partial again",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("hint lacks %q:\n%s", want, got)
		}
	}
	if strings.Count(got, "/etc/app") != 1 || strings.Contains(got, "/etc/q") {
		t.Errorf("hint groups by folder and leaves out accepted gaps:\n%s", got)
	}

	// A step failure or a stream error cannot be accepted: no hint.
	for _, other := range []v1alpha1.PassError{gap("", "stepFailed"), gap("stream", "stream"), gap("x", "other")} {
		out.Reset()
		printAcceptHint(&out, v1alpha1.DiscoverResult{Target: "web", Errors: append(r.Errors[:1:1], other)})
		if out.Len() != 0 {
			t.Errorf("an error with reason %s beside acceptable ones: want no hint, got:\n%s", other.Reason, out.String())
		}
	}
}

// A gap that names the folder that failed is accepted by that folder:
// files in several subfolders give one entry. A gap without it (an older
// generation) falls back to the file's own folder.
func TestAcceptHintNamesTheFailedFolder(t *testing.T) {
	named := func(scope, folder string) v1alpha1.PassError {
		return v1alpha1.PassError{Kind: "File", Scope: scope, Reason: "unsafeFolder",
			Message: "not read: a folder every user can change: " + folder}
	}
	r := v1alpha1.DiscoverResult{Target: "web", Errors: []v1alpha1.PassError{
		named("/etc/app/a/one.conf", "/etc/app"), named("/etc/app/b/two.conf", "/etc/app"),
		named("/etc/app/c/d/three.conf", "/etc/app"), named("/etc/lib/x.conf", "/etc/lib"),
		gap("/etc/old/sub/y.conf", "unsafeFolder"),
	}}
	var out bytes.Buffer
	printAcceptHint(&out, r)
	want := "- reason: unsafeFolder\n          paths:\n            - /etc/app\n            - /etc/lib\n            - /etc/old/sub\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("hint lacks %q:\n%s", want, out.String())
	}
	if strings.Contains(out.String(), "/etc/app/") {
		t.Errorf("hint names a subfolder of the failed folder:\n%s", out.String())
	}
}

func TestUsersHint(t *testing.T) {
	var out bytes.Buffer
	printUsersHint(&out, v1alpha1.DiscoverResult{Target: "web"})
	if out.Len() != 0 {
		t.Errorf("hint without users: %q", out.String())
	}
	printUsersHint(&out, v1alpha1.DiscoverResult{Target: "web", UsersNotRead: []string{"alice", "bob"}})
	if got := out.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "web: the files in the homes of alice, bob are not read") {
		t.Errorf("hint = %q, want one line naming the users", got)
	}
}

// Files that hold credentials are counted in one line of text output,
// never listed one by one; other accepted gaps stay listed.
func TestCredentialsCounted(t *testing.T) {
	cred := func(p string) v1alpha1.PassError {
		return v1alpha1.PassError{Kind: "File", Scope: p, Message: "not read: a file that holds credentials", Reason: "credentials", Accepted: true}
	}
	errs := []v1alpha1.PassError{cred("/etc/ssh/ssh_host_rsa_key"), cred("/etc/ssh/ssh_host_ed25519_key"),
		{Kind: "File", Scope: "/etc/gone", Message: "no longer exists", Reason: "vanished", Accepted: true}}

	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	printLastPassErrors(cmd, v1alpha1.Target{Status: &v1alpha1.TargetStatus{LastPass: &v1alpha1.PassSummary{Errors: errs}}})
	got := out.String()
	if strings.Contains(got, "ssh_host") || strings.Count(got, "(credentials)") != 1 || !strings.Contains(got, "2 file(s) that hold credentials") {
		t.Errorf("get: credentials not counted in one line:\n%s", got)
	}
	if !strings.Contains(got, "not read, accepted (vanished): File /etc/gone") {
		t.Errorf("get: another accepted gap is not listed:\n%s", got)
	}
	out.Reset()
	printCredentialsCount(&out, "web: ", errs[2:])
	if out.Len() != 0 {
		t.Errorf("a count without credentials: %q", out.String())
	}
}

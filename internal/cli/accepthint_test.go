// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"
	"testing"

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

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
)

// A warning logged before a failure comes first: under -o json the error
// object is always the last line of standard error.
func TestJSONErrorIsTheLastLineOfStderr(t *testing.T) {
	fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "web1 is down", Target: "web1"}
	}}
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), []string{"target", "show", "web1", "-o", "json"}, Options{
		Stdout: &stdout, Stderr: &stderr, Getenv: func(string) string { return "" },
		NewClient: func(o client.Options) (client.Interface, error) {
			o.Logger.Warn("the ssh configuration has a Match block that is ignored")
			return fc, nil
		},
	})
	if code != ExitConnection {
		t.Fatalf("exit %d", code)
	}
	lines := strings.Split(strings.TrimSuffix(stderr.String(), "\n"), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "Match block") {
		t.Fatalf("stderr:\n%s", stderr.String())
	}
	d := parseErrorDoc(t, lines[1]+"\n")
	if d.Error.Reason != "Unreachable" || d.Error.ExitCode != 3 {
		t.Errorf("last line: %+v", d.Error)
	}
}

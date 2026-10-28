// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// fakeClient stands in for the import: the command tests give it the
// answer they want.
type fakeClient struct {
	t             *testing.T
	importAnsible func(ImportRequest) (*ImportResponse, error)
}

// run runs the command line with args and returns the exit code, standard
// output and standard error.
func run(t *testing.T, fc *fakeClient, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), args, Options{
		Version: "v9",
		Stdout:  &stdout,
		Stderr:  &stderr,
		Import: func(_ context.Context, req ImportRequest) (*ImportResponse, error) {
			if fc.importAnsible == nil {
				fc.t.Errorf("unexpected import %+v", req)
				return nil, nil
			}
			return fc.importAnsible(req)
		},
	})
	return code, stdout.String(), stderr.String()
}

func TestUnknownCommandIsAUsageError(t *testing.T) {
	for _, args := range [][]string{{"frobnicate"}, {"import", "--nope"}, {"credential"}, {"credential", "put"}} {
		code, _, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage || !strings.HasPrefix(stderr, "error: ") {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr)
		}
	}
}

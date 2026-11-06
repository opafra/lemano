// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestEvidenceScript runs the evidence script on the test machine: the
// clock always comes back, and the stream is whole whatever logs the
// machine has.
func TestEvidenceScript(t *testing.T) {
	set := builtinKinds(t)
	script, err := EvidenceScript(testPass, set.Helpers(), 0, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, sh := range findShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			cmd := exec.Command(sh, "-n")
			cmd.Stdin = bytes.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s -n: %v\n%s", sh, err, out)
			}
			out := runScript(t, sh, script)
			got, err := ReadEvidence(context.Background(), bytes.NewReader(out), testPass, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Whole {
				t.Error("stream not whole")
			}
			clock := strings.Fields(string(got.Files["clock"]))
			// Seconds, offset, and the zone's name when /etc/localtime
			// names one.
			if len(clock) != 2 && len(clock) != 3 {
				t.Fatalf("clock = %q", got.Files["clock"])
			}
			if n, err := strconv.ParseInt(clock[0], 10, 64); err != nil || time.Since(time.Unix(n, 0)).Abs() > time.Minute {
				t.Errorf("clock = %q", clock[0])
			}
			for _, e := range got.Errors {
				if e.Kind != EvidenceKind || !PermissionDenied(e.Message) {
					t.Errorf("unexpected error: %+v", e)
				}
			}
		})
	}
}

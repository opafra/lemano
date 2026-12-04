// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"bytes"
	"context"
	"os"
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

// TestEvidenceSyncsTheJournal checks that, as root, the script asks the
// journal to store what was sent before it reads it: a sudo command run
// just before a pass would otherwise be missed.
func TestEvidenceSyncsTheJournal(t *testing.T) {
	set := builtinKinds(t)
	script, err := EvidenceScript(testPass, set.Helpers(), 0, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	logs, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logs.Close() })
	calls := filepath.Join(logs.Name(), "calls")
	fakes := map[string]string{
		"id":         "#!/bin/sh\necho 0\n",
		"sudo":       "#!/bin/sh\nexit 0\n",
		"journalctl": "#!/bin/sh\necho \"$*\" >>" + calls + "\n",
	}
	for name, body := range fakes {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil { //nolint:gosec // G306: a stand-in program must be executable
			t.Fatal(err)
		}
	}
	for _, sh := range findShells(t) {
		t.Run(filepath.Base(sh), func(t *testing.T) {
			_ = logs.Remove("calls")
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, sh, "-s")
			cmd.Stdin = bytes.NewReader(script)
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s -s: %v\n%s", sh, err, out)
			}
			b, err := logs.ReadFile("calls")
			if err != nil {
				t.Fatalf("journalctl was not run: %v", err)
			}
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			if len(lines) != 3 || lines[0] != "--sync" || !strings.Contains(lines[1], "_COMM=sudo") ||
				!strings.Contains(lines[2], "SYSLOG_IDENTIFIER=sudo") {
				t.Errorf("journalctl calls = %q, want --sync, then the queries", lines)
			}
		})
	}
}

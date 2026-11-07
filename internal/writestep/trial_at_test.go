// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A trial timed with at says when the job runs: the host reads the time
// at printed, and gives the seconds from now. A time it cannot use (past,
// not a date, or further off than at can have chosen) is replaced by the
// latest the job can run.
func TestTrialWithAtSaysWhenTheUndoRuns(t *testing.T) {
	if _, err := exec.LookPath("at"); err == nil {
		t.Skip("at is installed on this machine")
	}
	if _, err := exec.LookPath("date"); err != nil {
		t.Skip("no date")
	}
	run := func(t *testing.T, printed string) Answer {
		t.Helper()
		h := trialHost(t)
		if err := os.RemoveAll(h.systemdDir); err != nil {
			t.Fatal(err)
		}
		owner, group := h.owner()
		p := h.path("etc", "a.conf")
		s := h.write(p, []byte("a\n"), 0o644)
		req := h.trialRequest(90*time.Second, Write{Path: p, Content: []byte("b\n"), Mode: "0644", Owner: owner, Group: group, Expect: s})
		h.fake("at", `cat >"$CALLS.job"; echo "job 7 at `+printed+`" >&2`)
		h.fake("atrm", `:`)
		h.fake("atq", `:`)
		b, err := os.ReadFile(realTool(t, "sleep"))
		if err != nil {
			t.Fatal(err)
		}
		// comm is the name of the executable: a copy, a link would show sleep.
		atd := filepath.Join(h.bin, "atd")
		if err := os.WriteFile(atd, b, 0o755); err != nil { //nolint:gosec // a test copy of a system tool
			t.Fatal(err)
		}
		proc := exec.CommandContext(t.Context(), atd, "60") //nolint:gosec // the copy made above
		if err := proc.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = proc.Process.Kill(); _ = proc.Wait() })
		res := h.apply("sh", req)
		if a := res.Answers[0]; a.Op != OpTrial || a.Status != Applied {
			t.Fatalf("trial answer: %+v", a)
		}
		return res.Answers[0]
	}
	t.Run("the printed time", func(t *testing.T) {
		a := run(t, "$(date -d '+2 minutes' '+%a %b %e %H:%M:%S %Y')")
		if a.UndoIn < 115*time.Second || a.UndoIn > 125*time.Second {
			t.Errorf("UndoIn = %v, want about 2 minutes", a.UndoIn)
		}
	})
	t.Run("a time in the past", func(t *testing.T) {
		if a := run(t, "Tue Oct 27 12:00:00 2026"); a.UndoIn != 3*time.Minute {
			t.Errorf("UndoIn = %v, want the latest the job can run, 3m", a.UndoIn)
		}
	})
	t.Run("not a time", func(t *testing.T) {
		if a := run(t, "sometime soon"); a.UndoIn != 3*time.Minute {
			t.Errorf("UndoIn = %v, want 3m", a.UndoIn)
		}
	})
	t.Run("later than the latest", func(t *testing.T) {
		if a := run(t, "$(date -d '+30 minutes' '+%a %b %e %H:%M:%S %Y')"); a.UndoIn != 3*time.Minute {
			t.Errorf("UndoIn = %v, want 3m", a.UndoIn)
		}
	})
}

func TestParseTrialAnswerWithUndoTime(t *testing.T) {
	good := "H\twrite\t1\t0.1.0\nA\tT\t0a1b2c3d4e5f6a7b\tapplied\t-\t-\t125\nZ\t1\n"
	res, err := ParseResult(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Answers[0].UndoIn; got != 125*time.Second {
		t.Errorf("UndoIn = %v, want 125s", got)
	}
	for _, bad := range []string{
		"A\tT\t0a1b2c3d4e5f6a7b\tapplied\t-\t-\t0",
		"A\tT\t0a1b2c3d4e5f6a7b\tapplied\t-\t-\tsoon",
		"A\tT\t0a1b2c3d4e5f6a7b\tapplied\t-\t-\t999999",
		"A\tR\tssh.service\tapplied\t-\t-\t60",
	} {
		if _, err := ParseResult(strings.NewReader("H\twrite\t1\t0.1.0\n" + bad + "\nZ\t1\n")); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

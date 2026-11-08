// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests of the questions lemano revert asks, answered the way a person
// answers: the binary runs on a pseudo-terminal that util-linux's script
// makes, and the test types an answer when the question appears on it. The
// other revert tests give --auto-approve and --auto-confirm; the typed
// answers are tested here, and that none but "yes" approves.

// revertQuestionPrompt ends every question lemano revert asks.
const revertQuestionPrompt = "Enter a value: "

// terminal runs the binary on a pseudo-terminal with args and types
// answers[i] (and a newline) when the (i+1)th question has appeared. The
// terminal merges standard output and standard error, writes a carriage
// return before every line feed and echoes what is typed; the carriage
// returns are removed from the result, which holds both streams in
// Stdout. The run fails if the binary ends before every answer was
// typed, or still waits for one when answers are used up.
func (e *env) terminal(answers []string, args ...string) result {
	return e.terminalHold(nil, answers, args...)
}

// terminalHold is terminal with hold, when it is not nil, called with the
// index of the answer just before that answer is typed: a test that waits
// before it answers (a trial that runs out first) does so there.
func (e *env) terminalHold(hold func(answer int), answers []string, args ...string) result {
	e.t.Helper()
	return e.terminalAsking(revertQuestionPrompt, hold, answers, args...)
}

// terminalAsking is terminalHold for a command whose questions end with
// prompt.
func (e *env) terminalAsking(prompt string, hold func(answer int), answers []string, args ...string) result {
	e.t.Helper()
	script, err := exec.LookPath("script")
	if err != nil {
		e.t.Skip("util-linux script is not installed: the tests of typed answers need a pseudo-terminal")
	}
	quoted := make([]string, 0, len(args)+1)
	for _, a := range append([]string{binaryPath}, args...) {
		quoted = append(quoted, "'"+strings.ReplaceAll(a, "'", `'\''`)+"'")
	}
	// -e makes script exit with the status of the command. The file for
	// the typescript is /dev/null: the output is read from script's own.
	cmd := e.command(e.t.Context(), []string{"-q", "-e", "-c", strings.Join(quoted, " "), "/dev/null"})
	cmd.Path, cmd.Args = script, append([]string{"script"}, cmd.Args[1:]...)
	var out lockedBuffer
	cmd.Stdout, cmd.Stderr = &out, &out
	in, err := cmd.StdinPipe()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		e.t.Fatalf("start script: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	cmdline := "lemano " + strings.Join(args, " ")
	deadline := time.Now().Add(runTimeout)
	var runErr error
	next := 0
wait:
	for {
		select {
		case runErr = <-done:
			break wait
		default:
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			e.t.Fatalf("%s on a terminal did not finish in %s; it printed:\n%s", cmdline, runTimeout, out.String())
		}
		// The next answer is typed when its question is on the screen,
		// not after a delay.
		if next < len(answers) && strings.Count(out.String(), prompt) > next {
			if hold != nil {
				hold(next)
			}
			if _, err := io.WriteString(in, answers[next]+"\n"); err != nil {
				e.t.Fatalf("type %q: %v", answers[next], err)
			}
			next++
			continue
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = in.Close()
	printed := strings.ReplaceAll(out.String(), "\r", "")
	r := result{Code: codeOf(e.t, runErr), Stdout: printed}
	e.record(args, r)
	e.t.Logf("%s on a terminal, answers %q: exit %d\n%s", cmdline, answers, r.Code, r.Stdout)
	if next < len(answers) {
		e.t.Fatalf("%s ended after %d of %d questions", cmdline, next, len(answers))
	}
	if n := strings.Count(printed, prompt); n > len(answers) {
		e.t.Fatalf("%s asked %d questions, the test answers %d", cmdline, n, len(answers))
	}
	return r
}

// revertOnTerminal is revert on a terminal, expecting code.
func (r *revertCLI) revertOnTerminal(code int, answers []string, to int64, args ...string) result {
	r.t.Helper()
	all := append([]string{"revert", r.name, "--to", strconv.FormatInt(to, 10), "-f", r.e.targetsDir}, args...)
	res := r.e.terminal(answers, all...)
	if res.Code != code {
		r.t.Fatalf("lemano %s: exit code %d, want %d", strings.Join(all, " "), res.Code, code)
	}
	return res
}

// revertGenerations is the number of generations the history records for
// a revert.
func (r *revertCLI) revertGenerations() int {
	r.t.Helper()
	n := 0
	for _, g := range r.history().Generations {
		if g.Trigger == "revert" {
			n++
		}
	}
	return n
}

// drift runs a pass with the host as before sets it, then a pass with the
// host as after sets it (both are scripts run as root), and returns the
// generation of the first.
func (r *revertCLI) drift(before, after string) int64 {
	r.t.Helper()
	h := r.h.with(r.t)
	h.root(before)
	n := r.discover()
	h.root(after)
	r.discover()
	return n
}

func TestRevertTerminal(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	// The questions do not depend on the host's family or its sudo: the
	// other revert tests cover those.
	leaseExclusive(t, hostRevertDebian)
	r := newRevertCLI(t, hostRevertDebian, "", nil)
	typedYes(t, r)
	notApproved(t, r)
	typedTrialKept(t, r)
	typedTrialNotKept(t, r)
}

// Only "yes" typed at the question approves, and the preview on a
// terminal shows the lines of a world-readable file and never those of a
// file only its owner reads.
func typedYes(t *testing.T, r *revertCLI) {
	h := r.h.with(t)
	d := cliRevertDir
	marker := "s3cret-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	h.cleanup("rm -rf " + d)
	n := r.drift(fmt.Sprintf(`mkdir -p %[1]s
printf 'open-one\n' >%[1]s/typed-open.conf && chmod 0644 %[1]s/typed-open.conf
printf 'secret=%[2]s-one\n' >%[1]s/typed-secret.conf && chmod 0600 %[1]s/typed-secret.conf`, d, marker),
		fmt.Sprintf(`printf 'open-two\n' >%[1]s/typed-open.conf
printf 'secret=%[2]s-two\n' >%[1]s/typed-secret.conf`, d, marker))

	before := r.revertGenerations()
	out := r.revertOnTerminal(0, []string{"yes"}, n, d+"/typed-open.conf", d+"/typed-secret.conf")
	for _, want := range []string{
		"Do you want to revert these changes? Only 'yes' will be accepted.\n  Enter a value: ",
		"        --- " + d + "/typed-open.conf (live)\n",
		"        -open-two\n        +open-one\n",
		"  ~ " + d + "/typed-secret.conf\n      ~ content changes (not shown: the file may hold secrets, it is not world-readable)\n",
		"  applied  " + d + "/typed-open.conf\n",
		"  applied  " + d + "/typed-secret.conf\n",
		"Approved: yes typed at a terminal.\n",
	} {
		if !strings.Contains(out.Stdout, want) {
			t.Errorf("revert on a terminal lacks %q:\n%s", want, out.Stdout)
		}
	}
	if got := h.content(d+"/typed-open.conf") + h.content(d+"/typed-secret.conf"); got != "open-one\nsecret="+marker+"-one\n" {
		t.Errorf("files after the revert: %q", got)
	}
	var approval string
	var source *int64
	for _, g := range r.history().Generations {
		if g.Trigger == "revert" {
			approval, source = g.Approval, g.Source
		}
	}
	if r.revertGenerations() != before+1 || approval != "typed" || source == nil || *source != n {
		t.Errorf("history: approval %q, source %v; want one more revert, typed, from %d", approval, source, n)
	}
	r.noSecret(marker)
}

// Anything but "yes" cancels: no, y, a different case, an empty line.
func notApproved(t *testing.T, r *revertCLI) {
	h := r.h.with(t)
	d := cliRevertDir
	h.cleanup("rm -rf " + d)
	n := r.drift(fmt.Sprintf("mkdir -p %[1]s && printf 'one\\n' >%[1]s/declined.conf", d),
		fmt.Sprintf("printf 'two\\n' >%s/declined.conf", d))
	before := r.revertGenerations()
	for _, answer := range []string{"no", "y", "Yes", ""} {
		out := r.revertOnTerminal(1, []string{answer}, n, d+"/declined.conf")
		for _, want := range []string{"  Enter a value: ", "revert cancelled"} {
			if !strings.Contains(out.Stdout, want) {
				t.Errorf("answer %q: the output lacks %q:\n%s", answer, want, out.Stdout)
			}
		}
		if strings.Contains(out.Stdout, "applied") || strings.Contains(out.Stdout, "Approved") {
			t.Errorf("answer %q: the output reports a write:\n%s", answer, out.Stdout)
		}
		if got := h.content(d + "/declined.conf"); got != "two\n" {
			t.Fatalf("answer %q: the file was written: %q", answer, got)
		}
		h.noLeftovers(d)
		if left := h.trialLeftovers(); left != "" {
			t.Errorf("answer %q: a declined revert left %q", answer, left)
		}
	}
	if got := r.revertGenerations(); got != before {
		t.Errorf("declined reverts recorded %d generations", got-before)
	}
}

// A revert as a trial asks twice: the revert, then whether to keep it
// after the fresh login. Yes to both keeps it.
func typedTrialKept(t *testing.T, r *revertCLI) {
	h := r.h.with(t)
	dropin := "/etc/ssh/sshd_config.d/92-lemano-revert-cli-typed.conf"
	h.cleanup("rm -f " + dropin)
	n := r.drift("printf '# a\\n' >"+dropin, "printf '# b\\n' >"+dropin)
	out := r.revertOnTerminal(0, []string{"yes", "yes"}, n, dropin, "--trial=2m", "--reload", "sshd")
	for _, want := range []string{
		"Keep these changes? Only 'yes' will be accepted.\n  Enter a value: ",
		"Trial confirmed (yes typed at a terminal): the host keeps the changes.\n",
	} {
		if !strings.Contains(out.Stdout, want) {
			t.Errorf("trial on a terminal lacks %q:\n%s", want, out.Stdout)
		}
	}
	if got := h.content(dropin); got != "# a\n" {
		t.Errorf("drop-in after the trial: %q", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("a kept trial left: %q", left)
	}
	var revert, trial string
	for _, g := range r.history().Generations {
		switch {
		case g.Trigger == "revert":
			revert = g.Approval
		case g.Trigger == "trial" && g.Trial != nil && g.Trial.Outcome == "confirmed":
			trial = g.Approval
		}
	}
	if revert != "typed" || trial != "typed" {
		t.Errorf("history: revert approved %q, trial confirmed with %q; want both typed", revert, trial)
	}
}

// Yes to the revert and anything else to the question to keep it: the
// change is undone at once, and nothing stays on the host.
func typedTrialNotKept(t *testing.T, r *revertCLI) {
	h := r.h.with(t)
	dropin := "/etc/ssh/sshd_config.d/93-lemano-revert-cli-typed.conf"
	h.cleanup("rm -f " + dropin)
	n := r.drift("printf '# a\\n' >"+dropin, "printf '# b\\n' >"+dropin)
	out := r.revertOnTerminal(1, []string{"yes", "no"}, n, dropin, "--trial=2m", "--reload", "sshd")
	for _, want := range []string{
		"Keep these changes? Only 'yes' will be accepted.\n  Enter a value: ",
		"Not kept: the changes were undone at once.\n",
		"the trial was not kept; the changes were undone at once",
	} {
		if !strings.Contains(out.Stdout, want) {
			t.Errorf("trial on a terminal lacks %q:\n%s", want, out.Stdout)
		}
	}
	if got := h.content(dropin); got != "# b\n" {
		t.Errorf("drop-in after the trial was not kept: %q", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("a trial that was not kept left: %q", left)
	}
	var outcome string
	for _, g := range r.history().Generations {
		if g.Trigger == "trial" && g.Trial != nil {
			outcome = g.Trial.Outcome
		}
	}
	if outcome != "undone" {
		t.Errorf("the trial's outcome is %q, want undone", outcome)
	}
}

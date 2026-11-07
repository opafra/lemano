// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/opafra/lemano/internal/connector"
)

// Status is what became of one request.
type Status string

// The statuses of an answer.
const (
	// Applied: the request was carried out.
	Applied Status = "applied"
	// Skipped: nothing was touched. The file changed since the preview or
	// is not a regular file, there is nothing to reload, or the trial could
	// not be armed.
	Skipped Status = "skipped"
	// Failed: the request was tried and did not work, or could not be
	// tried.
	Failed Status = "failed"
)

// Answer is the step's answer to one request.
type Answer struct {
	// Op is the kind of request: [OpTrial], [OpWrite], [OpDelete],
	// [OpSysctl], [OpReload], and for the other two scripts [OpConfirm]
	// and [OpUndo].
	Op Op
	// Subject is what the request was about: the path of a file, a sysctl
	// key, a unit, a trial ID.
	Subject string
	Status  Status
	// SHA256 is the SHA-256 of the content written, in hexadecimal; set
	// for an applied write only.
	SHA256 string
	// Reason is a fixed text that says why a request was skipped or failed.
	// An applied request may carry a note (the folder could not be flushed,
	// the SELinux label could not be restored). It never holds file
	// content.
	Reason string
	// UndoIn, set for the answer to a trial armed with at, is how long
	// after the answer the host runs the undo: at works in whole minutes,
	// so this is later than the window. Zero when the host did not say.
	UndoIn time.Duration
}

// Result is what the step printed.
type Result struct {
	// ScriptVersion is the version in the header.
	ScriptVersion string
	// Answers are in the order of the requests, the trial first.
	Answers []Answer
	// Notes are diagnostics the step printed (E records): a refusal of
	// malformed requests, or stray output it dropped.
	Notes []string
}

// Limits on what a host may make the engine read.
const (
	maxLine   = 64 << 10
	maxAnswer = 1 << 16
	maxReason = 512
)

// ErrIncomplete means the step's output ended before its footer, or its
// footer disagrees with what was read: the script was cut off.
var ErrIncomplete = errors.New("the write step's output is incomplete")

// ParseResult reads the step's output. It fails with [ErrIncomplete] when
// the footer is missing or its count differs from the answers read, and
// with another error when a line is not in the format.
func ParseResult(r io.Reader) (*Result, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), maxLine)
	res := &Result{}
	line := 0
	footer := -1
	for sc.Scan() {
		line++
		text := sc.Text()
		if footer >= 0 {
			return nil, fmt.Errorf("line %d: output after the footer", line)
		}
		f := strings.Split(text, "\t")
		switch f[0] {
		case "H":
			if line != 1 || len(f) != 4 || f[1] != "write" || f[2] != "1" {
				return nil, fmt.Errorf("line %d: not a write step header", line)
			}
			res.ScriptVersion = f[3]
		case "A":
			if line == 1 {
				return nil, errors.New("line 1: no header")
			}
			a, err := parseAnswer(f)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", line, err)
			}
			if len(res.Answers) >= maxAnswer {
				return nil, fmt.Errorf("line %d: too many answers", line)
			}
			res.Answers = append(res.Answers, a)
		case "E":
			if len(f) != 2 {
				return nil, fmt.Errorf("line %d: malformed note", line)
			}
			msg, err := decodeText(f[1])
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", line, err)
			}
			res.Notes = append(res.Notes, reasonText(msg))
		case "Z":
			n, err := strconv.Atoi(strings.Join(f[1:], "\t"))
			if len(f) != 2 || err != nil || n < 0 {
				return nil, fmt.Errorf("line %d: malformed footer", line)
			}
			footer = n
		default:
			return nil, fmt.Errorf("line %d: unknown record", line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read the write step's output: %w", err)
	}
	if footer < 0 {
		return nil, ErrIncomplete
	}
	if footer != len(res.Answers) {
		return nil, fmt.Errorf("%w: the footer counts %d answers, %d were read", ErrIncomplete, footer, len(res.Answers))
	}
	return res, nil
}

func parseAnswer(f []string) (Answer, error) {
	if (len(f) != 6 && len(f) != 7) || len(f[1]) != 1 {
		return Answer{}, errors.New("malformed answer")
	}
	a := Answer{Op: Op(f[1][0]), Status: Status(f[3])}
	switch a.Op {
	case OpTrial, OpWrite, OpDelete, OpSysctl, OpReload, OpConfirm, OpUndo:
	default:
		return Answer{}, errors.New("unknown operation")
	}
	switch a.Status {
	case Applied, Skipped, Failed:
	default:
		return Answer{}, errors.New("unknown status")
	}
	if a.Op == OpWrite || a.Op == OpDelete {
		s, err := decodeText(f[2])
		if err != nil {
			return Answer{}, err
		}
		a.Subject = s
	} else {
		if f[2] == "" || len(f[2]) > 256 || strings.ContainsAny(f[2], " \t\n\x00") {
			return Answer{}, errors.New("malformed subject")
		}
		a.Subject = f[2]
	}
	if f[4] != "-" {
		if !sha256Re.MatchString(f[4]) {
			return Answer{}, errors.New("malformed SHA-256")
		}
		a.SHA256 = f[4]
	}
	if f[5] != "-" {
		reason, err := decodeText(f[5])
		if err != nil {
			return Answer{}, err
		}
		a.Reason = reasonText(reason)
	}
	if len(f) == 7 {
		if a.Op != OpTrial {
			return Answer{}, errors.New("malformed answer")
		}
		secs, err := strconv.Atoi(f[6])
		if err != nil || secs <= 0 || secs > 24*3600 {
			return Answer{}, errors.New("malformed undo time")
		}
		a.UndoIn = time.Duration(secs) * time.Second
	}
	return a, nil
}

// decodeText decodes a base64 field.
func decodeText(s string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return "", errors.New("malformed text")
	}
	return string(b), nil
}

// reasonText bounds a text the host printed and escapes its control
// characters, so that it is safe to show.
func reasonText(s string) string {
	if len(s) > maxReason {
		s = s[:maxReason]
		for !utf8.ValidString(s) && len(s) > 0 {
			s = s[:len(s)-1]
		}
	}
	q := strconv.QuoteToGraphic(s)
	return q[1 : len(q)-1]
}

// For returns the answer to a request, found by its operation and subject.
func (r *Result) For(op Op, subject string) (Answer, bool) {
	for _, a := range r.Answers {
		if a.Op == op && a.Subject == subject {
			return a, true
		}
	}
	return Answer{}, false
}

// Check returns an error unless the result holds exactly one answer for
// each request of req, in order, trial first. A refusal note is included in
// the error.
func (r *Result) Check(req Request) error {
	want := make([]Answer, 0, req.Count())
	if req.Trial != nil {
		want = append(want, Answer{Op: OpTrial, Subject: req.Trial.ID})
	}
	for _, c := range req.Ordered() {
		want = append(want, Answer{Op: c.op(), Subject: c.subject()})
	}
	if len(r.Answers) != len(want) {
		return fmt.Errorf("the write step gave %d answers to %d requests%s", len(r.Answers), len(want), r.noteSuffix())
	}
	for i, w := range want {
		if g := r.Answers[i]; g.Op != w.Op || g.Subject != w.Subject {
			return fmt.Errorf("the write step's answer %d is about %s %q, not %s %q", i+1, g.Op, g.Subject, w.Op, w.Subject)
		}
	}
	return nil
}

func (r *Result) noteSuffix() string {
	if len(r.Notes) == 0 {
		return ""
	}
	return ": " + strings.Join(r.Notes, "; ")
}

// maxOutput bounds what Run keeps of the step's standard output.
const maxOutput = 8 << 20

// Run sends the request to the host over the session and returns the
// answers, checked against the request. The script runs under sudo as the
// mode says; a write needs [connector.SudoRequired] unless the login owns
// the files. A non-zero exit status of the script is an error.
func Run(ctx context.Context, s connector.Session, req Request, sudo connector.SudoMode) (*Result, error) {
	script, err := Script(req)
	if err != nil {
		return nil, err
	}
	res, err := run(ctx, s, script, sudo, req.Timeout)
	if err != nil {
		return nil, err
	}
	if err := res.Check(req); err != nil {
		return nil, err
	}
	return res, nil
}

// Confirm keeps the changes of a trial: it stops the timer on the host and
// removes the trial's folder. The answer is skipped when the trial is no
// longer there.
func Confirm(ctx context.Context, s connector.Session, trialID string, sudo connector.SudoMode) (Answer, error) {
	script, err := ConfirmScript(trialID)
	if err != nil {
		return Answer{}, err
	}
	return runEntry(ctx, s, script, OpConfirm, trialID, sudo)
}

// Undo undoes a trial now, without waiting for its timer.
func Undo(ctx context.Context, s connector.Session, trialID string, sudo connector.SudoMode) (Answer, error) {
	script, err := UndoScript(trialID)
	if err != nil {
		return Answer{}, err
	}
	return runEntry(ctx, s, script, OpUndo, trialID, sudo)
}

func runEntry(ctx context.Context, s connector.Session, script []byte, op Op, id string, sudo connector.SudoMode) (Answer, error) {
	res, err := run(ctx, s, script, sudo, 0)
	if err != nil {
		return Answer{}, err
	}
	if len(res.Answers) != 1 || res.Answers[0].Op != op || res.Answers[0].Subject != id {
		return Answer{}, fmt.Errorf("the write step gave an unexpected answer%s", res.noteSuffix())
	}
	return res.Answers[0], nil
}

func run(ctx context.Context, s connector.Session, script []byte, sudo connector.SudoMode, timeout time.Duration) (*Result, error) {
	var out cappedBuffer
	out.limit = maxOutput
	r, err := s.Run(ctx, connector.Request{Script: script, Sudo: sudo, Stdout: &out, Timeout: timeout})
	if err != nil {
		return nil, fmt.Errorf("run the write step: %w", err)
	}
	if r.ExitStatus != 0 {
		return nil, fmt.Errorf("the write step exited with status %d%s", r.ExitStatus, stderrSuffix(r))
	}
	res, err := ParseResult(bytes.NewReader(out.buf.Bytes()))
	if err != nil {
		return nil, fmt.Errorf("%w%s", err, stderrSuffix(r))
	}
	return res, nil
}

// stderrSuffix returns what the script wrote on standard error, escaped,
// for an error message. The step writes no content there.
func stderrSuffix(r connector.Result) string {
	if len(r.Stderr) == 0 {
		return ""
	}
	return "; standard error: " + connector.EscapeDiagnostic(r.Stderr)
}

// cappedBuffer keeps at most limit bytes and drops the rest.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

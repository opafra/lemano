// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/testutil"
)

// simFile is a regular file on a simulated host.
type simFile struct {
	content            []byte
	mode, owner, group string
}

// simHost is a host that answers the engine's scripts from its state:
// the inventory and content scripts of a pass, the evidence script, and
// a write step that follows the contract of revert_step.go.
type simHost struct {
	mu      sync.Mutex
	files   map[string]simFile
	sysctls map[string]string
	// persisted maps a parameter to the file that sets it at boot; the
	// value is read from the file's "key = value" line.
	persisted map[string]string
	services  map[string]string // name -> fragmentPath
	privilege connector.Privilege
	// ufwOn makes the host read a ufw enabled in its configuration.
	ufwOn bool

	// beforeWrite runs when the write step starts, before any record.
	beforeWrite func(h *simHost)
	// loginFails makes every connection after the write fail.
	loginFails bool
	// refuseOpens refuses that many connections after the write, as sshd
	// does while it reloads.
	refuseOpens int
	// listenLost makes the SSH reload find that the server no longer
	// listens where the target connects: the host undoes the trial itself.
	listenLost bool
	// undoFails makes the undo at once fail; undone counts the undos run.
	undoFails bool
	undone    int
	// unfinished is the trial IDs the facts step reports as unfinished.
	unfinished string
	// failed is the part of them whose undo began and did not end.
	failed string
	// noTimer makes the trial record fail, as on a host with neither
	// systemd-run nor at.
	noTimer bool
	// atUndo, when set, is what the host says in the answer to the trial:
	// the seconds until its at job runs.
	atUndo int
	// trial holds the copies of a trial: the state before the write.
	trial *simTrial

	written bool
	scripts []simCall
}

type simTrial struct {
	id      string
	files   map[string]simFile
	sysctls map[string]string
}

type simCall struct {
	kind string // inventory, content, evidence, write, login
	// timeout is the request's time limit.
	timeout time.Duration
	sudo    connector.SudoMode
	// stdin holds the write step's records.
	stdin []byte
}

func newSimHost() *simHost {
	return &simHost{files: map[string]simFile{}, sysctls: map[string]string{}, persisted: map[string]string{}, services: map[string]string{}}
}

func (h *simHost) set(path, content, mode string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.files[path] = simFile{content: []byte(content), mode: mode, owner: "root", group: "root"}
}

func (h *simHost) get(path string) (simFile, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f, ok := h.files[path]
	return f, ok
}

func (h *simHost) calls(kind string) []simCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []simCall
	for _, c := range h.scripts {
		if c.kind == kind {
			out = append(out, c)
		}
	}
	return out
}

// fireTimer runs the trial's undo, as the host's timer does when the
// window ends.
func (h *simHost) fireTimer() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.trial == nil {
		return
	}
	h.files, h.sysctls = h.trial.files, h.trial.sysctls
	h.trial = nil
}

func (h *simHost) objects() []testutil.Object {
	var out []testutil.Object
	for _, p := range slices.Sorted(maps.Keys(h.files)) {
		f := h.files[p]
		sum := sha256.Sum256(f.content)
		out = append(out, testutil.Object{Kind: "File", ID: p, Fields: [][2]string{
			{"type", "file"}, {"owner", f.owner}, {"group", f.group}, {"mode", f.mode},
			{"mtime", "1700000000"}, {"size", strconv.Itoa(len(f.content))},
			{"sha256", hex.EncodeToString(sum[:])}, {"ownership", "none"},
		}})
	}
	for _, k := range slices.Sorted(maps.Keys(h.sysctls)) {
		fields := [][2]string{{"live", h.sysctls[k]}}
		if src, ok := h.persisted[k]; ok {
			if v, ok := h.fileValue(src, k); ok {
				fields = append(fields, [2]string{"persisted", v}, [2]string{"source", src},
					[2]string{"sources.0.file", src}, [2]string{"sources.0.value", v})
			}
		}
		out = append(out, testutil.Object{Kind: "Sysctl", ID: k, Fields: fields})
	}
	for _, s := range slices.Sorted(maps.Keys(h.services)) {
		out = append(out, testutil.Object{Kind: "Service", ID: s, Fields: [][2]string{
			{"loadState", "loaded"}, {"activeState", "active"}, {"fragmentPath", h.services[s]},
		}})
	}
	if h.ufwOn {
		out = append(out, testutil.Object{Kind: "FirewallRule", ID: "ufw/incoming/", Fields: [][2]string{
			{"backend", "ufw"}, {"entry", "policy"}, {"chain", "incoming"}, {"policy", "drop"}, {"active", "true"}, {"enabled", "true"},
		}})
	}
	return out
}

func (h *simHost) fileValue(path, key string) (string, bool) {
	f, ok := h.files[path]
	if !ok {
		return "", false
	}
	for line := range strings.SplitSeq(string(f.content), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v), true
		}
	}
	return "", false
}

// simConnector reaches simulated hosts by target name.
type simConnector struct {
	hosts map[string]*simHost
	opens int
	mu    sync.Mutex
}

func (c *simConnector) Open(_ context.Context, t connector.Target) (connector.Session, error) {
	h, ok := c.hosts[t.Name]
	if !ok {
		return nil, &connector.UnreachableError{Address: t.Address(), Err: errors.New("no such host")}
	}
	c.mu.Lock()
	c.opens++
	c.mu.Unlock()
	h.mu.Lock()
	fails := h.loginFails && h.written
	refused := h.refuseOpens > 0 && h.written
	if refused {
		h.refuseOpens--
	}
	h.mu.Unlock()
	if fails {
		// The new configuration refuses the login: the lockout.
		return nil, &connector.AuthError{Address: t.Address(), User: t.Login()}
	}
	if refused {
		// sshd reloading.
		return nil, &connector.UnreachableError{Address: t.Address(), Err: errors.New("connection refused")}
	}
	return &simSession{h: h, key: connector.HostKey{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint(t.Name)}}, nil
}

type simSession struct {
	h   *simHost
	key connector.HostKey
}

func (s *simSession) HostKey() connector.HostKey { return s.key }
func (s *simSession) Close() error               { return nil }

const simWriteMarker = "#lemano-test-write-step\n"

// simStep is the write step in these tests: it sends a marker and the
// records, in the host side's format, as the script, and reads the
// answers back.
type simStep struct{ ids int }

func (s *simStep) NewTrialID() (string, error) {
	s.ids++
	return fmt.Sprintf("%024x", s.ids), nil
}

func (s *simStep) Run(ctx context.Context, sess connector.Session, req WriteRequest, sudo connector.SudoMode) ([]WriteAnswer, error) {
	var b strings.Builder
	if req.Trial != nil {
		fmt.Fprintf(&b, "T\t%s\t%d\n", req.Trial.ID, int64(req.Trial.Window/time.Second))
	}
	for _, c := range req.Changes {
		switch c.Op {
		case stepWrite:
			v, content := c.Validator, "-"
			if v == "" {
				v = "-"
			}
			if len(c.Content) > 0 {
				content = base64.StdEncoding.EncodeToString(c.Content)
			}
			fmt.Fprintf(&b, "W\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", b64(c.Subject), c.Mode, c.Owner, c.Group, c.Expect, v, content)
		case stepDelete:
			fmt.Fprintf(&b, "D\t%s\t%s\n", b64(c.Subject), c.Expect)
		case stepSysctl:
			fmt.Fprintf(&b, "S\t%s\t%s\n", c.Subject, b64(c.Value))
		case stepReload:
			fmt.Fprintf(&b, "R\t%s\n", c.Subject)
		}
	}
	return s.exec(ctx, sess, b.String(), sudo, req.Timeout)
}

func (s *simStep) Undo(ctx context.Context, sess connector.Session, id string, sudo connector.SudoMode) (WriteAnswer, error) {
	answers, err := s.exec(ctx, sess, "U\t"+id+"\n", sudo, 0)
	if err != nil {
		return WriteAnswer{}, err
	}
	if len(answers) != 1 {
		return WriteAnswer{}, errors.New("no answer")
	}
	return answers[0], nil
}

func (p *prompts) ApproveRevert(_ context.Context, plan *v1alpha1.RevertPlan) (string, error) {
	p.plans = append(p.plans, plan)
	if !p.approve {
		return "", nil
	}
	return v1alpha1.ApprovalAutoApprove, nil
}

func (p *prompts) KeepTrial(_ context.Context, ts *v1alpha1.TrialStatus) (string, error) {
	p.trials = append(p.trials, ts)
	if !p.keep {
		return "", nil
	}
	return v1alpha1.ApprovalTyped, nil
}

func (s *simStep) Confirm(ctx context.Context, sess connector.Session, id string, sudo connector.SudoMode) (WriteAnswer, error) {
	answers, err := s.exec(ctx, sess, "C\t"+id+"\n", sudo, 0)
	if err != nil {
		return WriteAnswer{}, err
	}
	if len(answers) != 1 {
		return WriteAnswer{}, errors.New("no answer")
	}
	return answers[0], nil
}

func (s *simStep) exec(ctx context.Context, sess connector.Session, records string, sudo connector.SudoMode, timeout time.Duration) ([]WriteAnswer, error) {
	var out bytes.Buffer
	if _, err := sess.Run(ctx, connector.Request{Script: []byte(simWriteMarker + records), Sudo: sudo, Stdout: &out, Timeout: timeout}); err != nil {
		return nil, err
	}
	var answers []WriteAnswer
	for line := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
		f := strings.Split(line, "\t")
		if (len(f) != 6 && len(f) != 7) || f[0] != "A" {
			return nil, fmt.Errorf("bad answer %q", line)
		}
		a := WriteAnswer{Op: f[1][0], Subject: f[2], Status: f[3]}
		if a.Op == stepWrite || a.Op == stepDelete {
			a.Subject = mustDecode(f[2])
		}
		if f[4] != "-" {
			a.SHA256 = f[4]
		}
		if f[5] != "-" {
			a.Reason = mustDecode(f[5])
		}
		if len(f) == 7 {
			secs, _ := strconv.Atoi(f[6])
			a.UndoIn = time.Duration(secs) * time.Second
		}
		answers = append(answers, a)
	}
	return answers, nil
}

func mustDecode(s string) string {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func (s *simSession) Run(_ context.Context, req connector.Request) (connector.Result, error) {
	h := s.h
	script := req.Script
	priv := h.privilege
	if priv == "" {
		priv = connector.PrivilegeRoot
	}
	if req.Sudo == connector.SudoNever {
		priv = connector.PrivilegeUser
	}
	if req.Sudo == connector.SudoRequired && priv == connector.PrivilegeUser {
		return connector.Result{}, connector.ErrSudoNotPermitted
	}
	res := connector.Result{Privilege: priv}
	var out []byte
	h.mu.Lock()
	switch {
	case bytes.HasPrefix(script, []byte(simWriteMarker)):
		records := bytes.TrimPrefix(script, []byte(simWriteMarker))
		h.scripts = append(h.scripts, simCall{kind: "write", sudo: req.Sudo, timeout: req.Timeout, stdin: slices.Clone(records)})
		if hook := h.beforeWrite; hook != nil && !bytes.HasPrefix(records, []byte("C\t")) {
			h.beforeWrite = nil
			h.mu.Unlock()
			hook(h)
			h.mu.Lock()
		}
		out = h.write(records)
		h.written = true
	case string(script) == "exit 0\n":
		h.scripts = append(h.scripts, simCall{kind: "login", sudo: req.Sudo})
	case bytes.Contains(script, []byte("LEMANO_EVIDENCE_SINCE=")):
		h.scripts = append(h.scripts, simCall{kind: "evidence"})
		out = evidenceResponse(time.Now(), "").Stdout
	case !bytes.Contains(script, []byte("\nlemano_run ")):
		h.scripts = append(h.scripts, simCall{kind: "content"})
		var cs []testutil.Content
		for _, p := range slices.Sorted(maps.Keys(h.files)) {
			if slices.Contains(contentAsked(script), p) {
				cs = append(cs, testutil.Content{Path: p, Data: h.files[p].content})
			}
		}
		out = testutil.Stream{Contents: cs}.Bytes()
	default:
		h.scripts = append(h.scripts, simCall{kind: "inventory"})
		facts := testutil.DebianFacts("web-07")
		if h.unfinished != "" {
			facts = testutil.SetFact(facts, "lemano.unfinishedTrials", h.unfinished)
		}
		if h.failed != "" {
			facts = testutil.SetFact(facts, "lemano.failedUndos", h.failed)
		}
		out = testutil.Stream{Facts: facts, Objects: h.objects()}.Bytes()
	}
	h.mu.Unlock()
	if req.Stdout != nil {
		if _, err := req.Stdout.Write(out); err != nil {
			return res, err
		}
	}
	return res, nil
}

// write carries out the records as the contract says and returns the
// answers. The caller holds h.mu.
func (h *simHost) write(records []byte) []byte {
	var out bytes.Buffer
	// The host side's answer: OP SUBJECT STATUS SHA REASON, the subject
	// in base64 for a path, "-" for an empty field.
	answer := func(op byte, id, result, reason, sum string) {
		if sum == "" {
			sum = "-"
		}
		if op == 'W' || op == 'D' {
			id = b64(id)
		}
		r := "-"
		if reason != "" {
			r = b64(reason)
		}
		fmt.Fprintf(&out, "A\t%c\t%s\t%s\t%s\t%s\n", op, id, result, sum, r)
	}
	dec := func(s string) string {
		if s == "-" {
			return ""
		}
		return mustDecode(s)
	}
	trialFailed := false
	sc := bufio.NewScanner(bytes.NewReader(records))
	sc.Buffer(nil, 64<<20)
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		switch f[0] {
		case "T":
			if h.noTimer {
				trialFailed = true
				answer('T', f[1], "failed", "neither systemd-run nor at", "")
				continue
			}
			h.trial = &simTrial{id: f[1], files: maps.Clone(h.files), sysctls: maps.Clone(h.sysctls)}
			if h.atUndo > 0 {
				fmt.Fprintf(&out, "A\tT\t%s\tapplied\t-\t-\t%d\n", f[1], h.atUndo)
				continue
			}
			answer('T', f[1], "applied", "", "")
		case "C":
			if h.trial == nil || h.trial.id != f[1] {
				answer('C', f[1], "skipped", "there is no such trial", "")
				continue
			}
			h.trial = nil
			answer('C', f[1], "applied", "", "")
		case "U":
			if h.undoFails {
				answer('U', f[1], "failed", "the timer could not be stopped", "")
				continue
			}
			if h.trial == nil || h.trial.id != f[1] {
				answer('U', f[1], "skipped", "there is no pending trial with this ID", "")
				continue
			}
			h.files, h.sysctls = h.trial.files, h.trial.sysctls
			h.trial = nil
			h.undone++
			answer('U', f[1], "applied", "", "")
		case "W":
			path, expected, validator := dec(f[1]), f[5], f[6]
			if trialFailed {
				answer('W', path, "skipped", "no trial", "")
				continue
			}
			cur, exists := h.files[path]
			now := expectAbsent
			if exists {
				sum := sha256.Sum256(cur.content)
				now = hex.EncodeToString(sum[:])
			}
			content := []byte(dec(f[7]))
			switch {
			case now != expected:
				answer('W', path, "skipped", reasonStale, "")
			case validator == "sshd" && bytes.Contains(content, []byte("INVALID")):
				answer('W', path, "failed", "sshd -t refused the new file", "")
			default:
				h.files[path] = simFile{content: content, mode: f[2], owner: f[3], group: f[4]}
				sum := sha256.Sum256(content)
				answer('W', path, "applied", "", hex.EncodeToString(sum[:]))
			}
		case "D":
			path := dec(f[1])
			cur, exists := h.files[path]
			sum := sha256.Sum256(cur.content)
			if !exists || hex.EncodeToString(sum[:]) != f[2] {
				answer('D', path, "skipped", reasonStale, "")
				continue
			}
			delete(h.files, path)
			answer('D', path, "applied", "", "")
		case "S":
			key, value := f[1], dec(f[2])
			h.sysctls[key] = value
			answer('S', key, "applied", "", "")
		case "R":
			if h.listenLost && h.trial != nil && h.undoFails {
				answer('R', f[1], "failed", reasonListenUndoFailed, "")
				continue
			}
			if h.listenLost && h.trial != nil {
				h.files, h.sysctls = h.trial.files, h.trial.sysctls
				h.trial = nil
				h.undone++
				answer('R', f[1], "failed", reasonListenUndone, "")
				continue
			}
			answer('R', f[1], "applied", "", "")
		}
	}
	return out.Bytes()
}

// newRevertHarness is an engine with the built-in kinds reaching one
// simulated host, web-07, with the test write step.
func newRevertHarness(t *testing.T) (*harness, *simHost, *simConnector) {
	t.Helper()
	h := newBuiltinHarness(t)
	host := newSimHost()
	sc := &simConnector{hosts: map[string]*simHost{"web-07": host}}
	h.eng.connect = func(bool) (connector.Connector, error) { return testutil.WithPassIDs(sc), nil }
	h.eng.writeStep = &simStep{}
	return h, host, sc
}

// prompts answers a revert's questions in tests.
type prompts struct {
	approve, keep bool
	plans         []*v1alpha1.RevertPlan
	trials        []*v1alpha1.TrialStatus
}

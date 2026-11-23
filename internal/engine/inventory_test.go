// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
)

// splitSession answers each script of a split inventory by the step it
// runs, and counts how many run at the same time.
type splitSession struct {
	n       int
	answers map[string]string // by kind; "fact" for the facts script
	fail    string            // the kind whose script does not finish
	failErr error             // its error; a plain one when nil
	running atomic.Int32
	most    atomic.Int32
	mu      sync.Mutex
	scripts []string
}

func (s *splitSession) HostKey() connector.HostKey { return connector.HostKey{} }
func (s *splitSession) Close() error               { return nil }
func (s *splitSession) Concurrency(context.Context, connector.SudoMode) (int, error) {
	return s.n, nil
}

func (s *splitSession) Run(_ context.Context, req connector.Request) (connector.Result, error) {
	cur := s.running.Add(1)
	defer s.running.Add(-1)
	for {
		m := s.most.Load()
		if cur <= m || s.most.CompareAndSwap(m, cur) {
			break
		}
	}
	s.mu.Lock()
	s.scripts = append(s.scripts, string(req.Script))
	s.mu.Unlock()
	kind := ""
	for k := range s.answers {
		if strings.Contains(string(req.Script), "\nlemano_run "+k+" '") {
			kind = k
		}
	}
	time.Sleep(20 * time.Millisecond)
	if kind == s.fail {
		if s.failErr != nil {
			return connector.Result{}, s.failErr
		}
		return connector.Result{}, errors.New("cut")
	}
	_, _ = io.WriteString(req.Stdout, "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\n"+s.answers[kind]+"Z\t"+counts(s.answers[kind])+"\t2026-10-31T10:00:01Z\n")
	return connector.Result{Privilege: connector.PrivilegeRoot}, nil
}

func counts(records string) string {
	n := map[byte]int{}
	for l := range strings.SplitSeq(strings.TrimSuffix(records, "\n"), "\n") {
		if l != "" {
			n[l[0]]++
		}
	}
	out := "H=1"
	for _, t := range []byte("CEFO") {
		if n[t] > 0 {
			out += "," + string(t) + "=" + strconv.Itoa(n[t])
		}
	}
	return out
}

func inventoryOptions() discovery.InventoryOptions {
	return discovery.InventoryOptions{
		PassID: "pass-1",
		Steps: []discovery.Step{
			{Kind: "Sysctl", Script: "echo sysctl"},
			{Kind: "Package", Script: "echo package"},
			{Kind: "File", Script: "echo file"},
			{Kind: "Cron", Script: "echo cron"},
		},
	}
}

// The steps run at the same time, never more than the session allows,
// and their streams are merged in the steps' order, each kind's errors
// kept.
func TestInventoryConcurrent(t *testing.T) {
	s := &splitSession{n: 2, answers: map[string]string{
		"fact":    "F\thostname\taG9zdA==\n",
		"Sysctl":  "O\tSysctl\ta2V5\tdmFsdWU=\tMQ==\n",
		"Package": "E\tPackage\t\tc3RvcHBlZA==\n",
		"File":    "O\tFile\tL2V0Yy9h\tbW9kZQ==\tMDY0NA==\n",
		"Cron":    "",
	}}
	p := &pass{}
	out, res, runErr, err := p.runInventory(context.Background(), s, inventoryOptions(), time.Minute, slog.New(slog.DiscardHandler))
	if err != nil || runErr != nil {
		t.Fatalf("runInventory: %v, %v", err, runErr)
	}
	if res.Privilege != connector.PrivilegeRoot {
		t.Errorf("privilege = %q", res.Privilege)
	}
	want := "H\t1\t0.4.0\tpass-1\t2026-10-31T10:00:00Z\n" + s.answers["fact"] + s.answers["Sysctl"] + s.answers["Package"] + s.answers["File"] +
		"Z\tH=1,E=1,F=1,O=2\t2026-10-31T10:00:01Z\n"
	if string(out) != want {
		t.Errorf("stream:\n%s\nwant:\n%s", out, want)
	}
	if len(s.scripts) != 5 {
		t.Errorf("%d scripts, want 5 (facts and four kinds)", len(s.scripts))
	}
	if m := s.most.Load(); m != 2 {
		t.Errorf("at most %d scripts at once, want 2", m)
	}
	// The slowest kinds start first. The two workers take File and the
	// next script, and either may reach the session first; no third
	// script starts before one of them returns.
	if !slices.ContainsFunc(s.scripts[:2], func(sc string) bool {
		return strings.Contains(sc, "\nlemano_run File '")
	}) {
		t.Errorf("File's script is not among the first two started")
	}
	// Only the facts script reads the facts.
	nfacts := 0
	for _, sc := range s.scripts {
		if strings.Contains(sc, "\nlemano_run fact '") {
			nfacts++
		}
	}
	if nfacts != 1 {
		t.Errorf("%d scripts read the facts, want 1", nfacts)
	}
}

// A step whose script does not finish makes the whole inventory a run
// error, as one script cut short does.
func TestInventoryConcurrentCut(t *testing.T) {
	s := &splitSession{n: 4, fail: "Cron", answers: map[string]string{"fact": "", "Sysctl": "", "Package": "", "File": "", "Cron": ""}}
	p := &pass{}
	_, _, runErr, err := p.runInventory(context.Background(), s, inventoryOptions(), time.Minute, slog.New(slog.DiscardHandler))
	if err != nil || runErr == nil {
		t.Fatalf("runInventory: %v, %v; want a run error", err, runErr)
	}
}

// A session that must run one script at a time gets the whole inventory
// in one script, as before.
func TestInventoryOneScript(t *testing.T) {
	s := &splitSession{n: 1, answers: map[string]string{"fact": "F\thostname\taG9zdA==\n"}}
	p := &pass{}
	if _, _, runErr, err := p.runInventory(context.Background(), s, inventoryOptions(), time.Minute, slog.New(slog.DiscardHandler)); err != nil || runErr != nil {
		t.Fatalf("runInventory: %v, %v", err, runErr)
	}
	if len(s.scripts) != 1 {
		t.Fatalf("%d scripts, want 1", len(s.scripts))
	}
	for _, k := range []string{"fact", "Sysctl", "Package", "File", "Cron"} {
		if !strings.Contains(s.scripts[0], "\nlemano_run "+k+" '") {
			t.Errorf("the script does not run %s", k)
		}
	}
}

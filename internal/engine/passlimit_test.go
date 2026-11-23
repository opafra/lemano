// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/testutil"
)

// The pass time limit stops a kind's script after the facts were read:
// the kinds that finished stay, and the stopped kind is reported not
// read for that reason, in a whole stream.
func TestInventoryPassLimitKeepsWhatWasRead(t *testing.T) {
	s := &splitSession{n: 4, fail: "File", failErr: &connector.TimeoutError{Phase: connector.PhasePass, Limit: time.Minute},
		answers: map[string]string{"fact": "F\thostname\taG9zdA==\n", "Sysctl": "O\tSysctl\ta2V5\tdmFsdWU=\tMQ==\n", "Package": "", "File": "", "Cron": ""}}
	p := &pass{}
	out, _, runErr, err := p.runInventory(context.Background(), s, inventoryOptions(), time.Minute, slog.New(slog.DiscardHandler))
	if err != nil || runErr != nil {
		t.Fatalf("runInventory: %v, %v; want what was read kept", err, runErr)
	}
	cut := "E\tFile\t\t" + base64.StdEncoding.EncodeToString([]byte(discovery.MessagePassTimeLimit)) + "\n"
	if !strings.Contains(string(out), cut) || !strings.Contains(string(out), "O\tSysctl\t") || !strings.Contains(string(out), "\nZ\t") {
		t.Errorf("stream:\n%s\nwant Sysctl's object, File not read for the time limit and a footer", out)
	}
	if !slices.Equal(p.cutKinds, []string{"File"}) {
		t.Errorf("cut kinds = %v, want [File]", p.cutKinds)
	}
	if r := discovery.ReasonOf("File", "", discovery.MessagePassTimeLimit); r != v1alpha1.ReasonPassTimeLimit {
		t.Errorf("reason = %q, want the one the API names", r)
	}
}

// Without the facts, or for any failure but the pass time limit, the
// inventory is not whole.
func TestInventoryCutWithoutFacts(t *testing.T) {
	limit := &connector.TimeoutError{Phase: connector.PhasePass, Limit: time.Minute}
	for _, tc := range []struct {
		fail string
		err  error
	}{
		{"fact", limit},
		{"File", &connector.TimeoutError{Phase: connector.PhaseCommand, Limit: time.Minute}},
	} {
		s := &splitSession{n: 4, fail: tc.fail, failErr: tc.err, answers: map[string]string{"fact": "", "Sysctl": "", "Package": "", "File": "", "Cron": ""}}
		p := &pass{}
		if _, _, runErr, err := p.runInventory(context.Background(), s, inventoryOptions(), time.Minute, slog.New(slog.DiscardHandler)); err != nil || runErr == nil {
			t.Errorf("%s stopped by %v: runInventory %v, %v; want a run error", tc.fail, tc.err, err, runErr)
		}
	}
}

// The pass time limit stops the content read: the files received whole
// are kept in a partial generation, the others are not read for that
// reason, the result counts them and names the setting, and the next
// pass fetches only those.
func TestContentCutByThePassLimit(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = testKinds(t)
	a, b, c := []byte("a\n"), []byte("b\n"), []byte("c\n")
	files := func() fake.Response {
		return inventory(fileObj("/etc/a", a, "t"), fileObj("/etc/b", b, "t"), fileObj("/etc/c", c, "t"))
	}
	cut := testutil.Stream{Contents: []testutil.Content{{Path: "/etc/a", Data: a}, {Path: "/etc/b", Data: b}}, NoFooter: true}
	h.host("web-07",
		files(),
		fake.Response{Stdout: cut.Bytes(), Err: &connector.TimeoutError{Phase: connector.PhasePass, Limit: 10 * time.Minute}},
		files(),
		contentResponse(testutil.Content{Path: "/etc/b", Data: b}, testutil.Content{Path: "/etc/c", Data: c}),
	)
	tg := target("web-07", nil)

	res := h.discoverFull(t, tg)
	if res.Result != v1alpha1.PassPartial || res.Generation == nil {
		t.Fatalf("pass = %+v, want partial with a generation", res)
	}
	notRead := map[string]string{}
	for _, e := range res.Errors {
		notRead[e.Scope] = e.Reason
	}
	if notRead["/etc/b"] != discovery.ReasonPassTimeLimit || notRead["/etc/c"] != discovery.ReasonPassTimeLimit || notRead["/etc/a"] != "" {
		t.Errorf("errors = %+v, want b and c not read for the time limit, a read", res.Errors)
	}
	tl := res.TimeLimit
	if tl == nil || tl.FilesRead != 1 || tl.FilesNotRead != 2 || tl.Setting != "spec.timeouts.pass" || tl.Limit == "" {
		t.Errorf("time limit = %+v, want 1 file read, 2 not, and the setting", tl)
	}
	if st := h.record(t, 0, "File//etc/a")["status"].(map[string]any); st["content"] == nil {
		t.Errorf("a's content is not kept: %v", st)
	}

	second := h.discoverFull(t, tg)
	if second.Generation == nil || second.TimeLimit != nil {
		t.Fatalf("second pass = %+v, want a generation and no time limit", second)
	}
	last := h.fake.Calls()[3].Script
	if n := bytes.Count(last, []byte("\nlemano_content ")); n != 2 || bytes.Contains(last, []byte(b64("/etc/a"))) {
		t.Errorf("the second content script asks for %d files, want b and c only", n)
	}
}

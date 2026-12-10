// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: Apache-2.0

package engine

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

var ignoreMessage = cmpopts.IgnoreFields(resultView{}, "Message")

func TestDiscoverWritesGenerationZeroThenNothing(t *testing.T) {
	h := newHarness(t)
	facts := testutil.DebianFacts("web-07")
	h.host("web-07", ok(facts), ok(facts))
	ts := []targets.Target{target("web-07", nil)}

	first := h.discover(t, ts)
	second := h.discover(t, ts)
	want := []resultView{
		{Target: "web-07", Result: "changed", Generation: 0, Privilege: "root"},
		{Target: "web-07", Result: "unchanged", Generation: -1, Privilege: "root"},
	}
	if diff := cmp.Diff(want, append(first, second...), ignoreMessage); diff != "" {
		t.Errorf("results (-want +got):\n%s", diff)
	}

	hist, err := h.eng.History(t.Context(), "web-07", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist.Generations) != 1 || hist.Generations[0].Summary != "first discovery" {
		t.Errorf("generations = %+v, want only generation 0", hist.Generations)
	}
	var results []v1alpha1.PassResult
	for _, p := range hist.Passes {
		results = append(results, p.Result)
	}
	if diff := cmp.Diff([]v1alpha1.PassResult{"changed", "unchanged"}, results); diff != "" {
		t.Errorf("pass results (-want +got):\n%s", diff)
	}

	tgt, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	st := tgt.Status
	if st.Facts == nil || st.Facts.Family != "debian" || st.Facts.Hostname != "web-07" || st.Facts.HostKeySHA256 != testutil.Fingerprint("web-07") {
		t.Errorf("facts = %+v", st.Facts)
	}
	if st.Identity == nil || st.Identity.MachineAppID != testutil.MachineAppID {
		t.Errorf("identity = %+v", st.Identity)
	}
	wantLabels := map[string]string{"os": "debian", "os.version": "12", "family": "debian", "arch": "x86_64"}
	if diff := cmp.Diff(wantLabels, st.DerivedLabels); diff != "" {
		t.Errorf("derived labels (-want +got):\n%s", diff)
	}
	if st.LastPass == nil || st.LastPass.Result != v1alpha1.PassUnchanged {
		t.Errorf("last pass = %+v", st.LastPass)
	}

	// The volatile facts stay out of the generation.
	g, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(g.Observation.Facts, []byte("bootAppId")) || bytes.Contains(g.Observation.Facts, []byte("uptime")) {
		t.Errorf("generation facts hold volatile facts: %s", g.Observation.Facts)
	}
	if g.Trigger.Type != store.TriggerDiscover || g.Trigger.Run == "" || g.Trigger.Actor == nil || g.Trigger.Via != "cli" {
		t.Errorf("trigger = %+v", g.Trigger)
	}
	if !strings.HasPrefix(g.Observation.PassID, "pass-") || !strings.HasPrefix(g.Trigger.Run, "run-") {
		t.Errorf("ids: pass %q, run %q", g.Observation.PassID, g.Trigger.Run)
	}
}

func TestDiscoverCountedFactChangeWritesGeneration(t *testing.T) {
	h := newHarness(t)
	before := testutil.DebianFacts("web-07")
	after := testutil.SetFact(before, discovery.FactHostname, "web-08")
	h.host("web-07", ok(before), ok(after))
	ts := []targets.Target{target("web-07", nil)}
	h.discover(t, ts)
	got := h.discover(t, ts)
	if got[0].Result != "changed" || got[0].Generation != 1 {
		t.Fatalf("second pass = %+v, want changed with generation 1", got[0])
	}
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []v1alpha1.FactChange{{Name: "hostname", Old: json.RawMessage(`"web-07"`), New: json.RawMessage(`"web-08"`)}}
	if diff := cmp.Diff(want, d.Facts); diff != "" {
		t.Errorf("diff facts (-want +got):\n%s", diff)
	}
	if len(d.Objects.Added)+len(d.Objects.Removed)+len(d.Objects.Changed) != 0 {
		t.Errorf("object diff = %+v, want empty", d.Objects)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if s := hist.Generations[1].Summary; s != "changed: hostname" {
		t.Errorf("summary = %q", s)
	}
}

func TestRebootIsRecordedWithoutGeneration(t *testing.T) {
	h := newHarness(t)
	facts := testutil.DebianFacts("web-07")
	rebooted := testutil.SetFact(facts, discovery.FactBootAppID, "0e8a3b7c-1d2f-4a5b-8c6d-7e8f9a0b1c2d")
	rebooted = testutil.SetFact(rebooted, discovery.FactUptimeSeconds, "42")
	h.host("web-07", ok(facts), ok(rebooted), ok(rebooted))
	ts := []targets.Target{target("web-07", nil)}
	got := append(append(h.discover(t, ts), h.discover(t, ts)...), h.discover(t, ts)...)
	want := []resultView{
		{Target: "web-07", Result: "changed", Generation: 0, Privilege: "root"},
		{Target: "web-07", Result: "unchanged", Generation: -1, Privilege: "root", Rebooted: true},
		{Target: "web-07", Result: "unchanged", Generation: -1, Privilege: "root"},
	}
	if diff := cmp.Diff(want, got, ignoreMessage); diff != "" {
		t.Errorf("results (-want +got):\n%s", diff)
	}
	hist, err := h.eng.History(t.Context(), "web-07", true)
	if err != nil {
		t.Fatal(err)
	}
	if !hist.Passes[1].Rebooted || hist.Passes[2].Rebooted {
		t.Errorf("rebooted flags = %v %v %v", hist.Passes[0].Rebooted, hist.Passes[1].Rebooted, hist.Passes[2].Rebooted)
	}
}

func TestMemorySizeWithinOnePercentIsNoChange(t *testing.T) {
	h := newHarness(t)
	facts := testutil.DebianFacts("web-07") // 8589934592 bytes
	rebooted := testutil.SetFact(facts, discovery.FactBootAppID, "0e8a3b7c-1d2f-4a5b-8c6d-7e8f9a0b1c2d")
	smaller := testutil.SetFact(rebooted, discovery.FactMemoryBytes, "8589410304") // 512 KiB less
	larger := testutil.SetFact(rebooted, discovery.FactMemoryBytes, "8675833856")  // just under 1% more than the first
	resized := testutil.SetFact(rebooted, discovery.FactMemoryBytes, "17179869184")
	h.host("web-07", ok(facts), ok(smaller), ok(larger), ok(resized))
	ts := []targets.Target{target("web-07", nil)}
	var got []resultView
	for range 4 {
		got = append(got, h.discover(t, ts)...)
	}
	want := []resultView{
		{Target: "web-07", Result: "changed", Generation: 0, Privilege: "root"},
		{Target: "web-07", Result: "unchanged", Generation: -1, Privilege: "root", Rebooted: true},
		{Target: "web-07", Result: "unchanged", Generation: -1, Privilege: "root"},
		{Target: "web-07", Result: "changed", Generation: 1, Privilege: "root"},
	}
	if diff := cmp.Diff(want, got, ignoreMessage); diff != "" {
		t.Fatalf("results (-want +got):\n%s", diff)
	}
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wantFacts := []v1alpha1.FactChange{{Name: "memoryBytes", Old: json.RawMessage(`8589934592`), New: json.RawMessage(`17179869184`)}}
	if diff := cmp.Diff(wantFacts, d.Facts); diff != "" {
		t.Errorf("diff facts (-want +got):\n%s", diff)
	}
}

func TestKeepMemorySize(t *testing.T) {
	size := func(n int64) *int64 { return &n }
	for _, tc := range []struct {
		name      string
		prev, cur *int64
		want      *int64
	}{
		{"same", size(1000), size(1000), size(1000)},
		{"just under 1% less", size(1000), size(991), size(1000)},
		{"just under 1% more", size(1000), size(1009), size(1000)},
		{"1% less", size(1000), size(990), size(990)},
		{"1% more", size(1000), size(1010), size(1010)},
		{"no earlier size", nil, size(1000), size(1000)},
		{"no size now", size(1000), nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur := discovery.Facts{MemoryBytes: tc.cur}
			keepMemorySize(discovery.Facts{MemoryBytes: tc.prev}, &cur)
			if diff := cmp.Diff(tc.want, cur.MemoryBytes); diff != "" {
				t.Errorf("memory size (-want +got):\n%s", diff)
			}
		})
	}
}

func TestNoSudoPassRecordsUserPrivilege(t *testing.T) {
	h := newHarness(t)
	resp := ok(testutil.DebianFacts("nosudo"))
	resp.Privilege = connector.PrivilegeUser
	h.host("nosudo", resp)
	got := h.discover(t, []targets.Target{target("nosudo", nil)})
	if got[0].Result != "changed" || got[0].Privilege != "user" || got[0].Generation != 0 {
		t.Errorf("result = %+v, want changed, privilege user, generation 0", got[0])
	}
	hist, err := h.eng.History(t.Context(), "nosudo", true)
	if err != nil {
		t.Fatal(err)
	}
	if hist.Passes[0].Privilege != "user" {
		t.Errorf("recorded privilege = %q", hist.Passes[0].Privilege)
	}
}

func TestCutOffStreamIsPartial(t *testing.T) {
	h := newHarness(t)
	h.host("web-07", fake.Response{Stdout: testutil.Stream{Facts: testutil.DebianFacts("web-07"), NoFooter: true}.Bytes(), ExitStatus: 1})
	got := h.discover(t, []targets.Target{target("web-07", nil)})
	if got[0].Result != "partial" || got[0].Generation != -1 || got[0].Reason != "" {
		t.Errorf("result = %+v, want partial without generation or error", got[0])
	}
	hist, err := h.eng.History(t.Context(), "web-07", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist.Generations) != 0 {
		t.Errorf("generations = %d, want 0", len(hist.Generations))
	}
	var sawWire bool
	for _, e := range hist.Passes[0].Errors {
		if e.Kind == "wire" && strings.Contains(e.Message, "footer") {
			sawWire = true
		}
	}
	if !sawWire {
		t.Errorf("pass errors = %+v, want the missing footer", hist.Passes[0].Errors)
	}
}

// TestPassErrorsAreSorted checks that the errors of a pass are recorded
// by kind, scope and message, whatever order the host listed its files in.
func TestPassErrorsAreSorted(t *testing.T) {
	h := newHarness(t)
	h.host("web-07", fake.Response{Stdout: testutil.Stream{Facts: testutil.DebianFacts("web-07"), KindErrors: []testutil.KindError{
		{Kind: "File", Scope: "/etc/ssh/ssh_host_rsa_key", Message: "not read: a file that holds credentials"},
		{Kind: "File", Scope: "/etc/ssh/ssh_host_ecdsa_key", Message: "not read: a file that holds credentials"},
		{Kind: "Cron", Scope: "/etc/cron.d", Message: "z"},
		{Kind: "File", Scope: "/etc/ssh/ssh_host_ecdsa_key", Message: "a"},
	}}.Bytes()})
	h.discover(t, []targets.Target{target("web-07", nil)})
	hist, err := h.eng.History(t.Context(), "web-07", true)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range hist.Passes[0].Errors {
		if e.Kind == "File" || e.Kind == "Cron" {
			got = append(got, e.Kind+" "+e.Scope+" "+e.Message)
		}
	}
	want := []string{
		"Cron /etc/cron.d z",
		"File /etc/ssh/ssh_host_ecdsa_key a",
		"File /etc/ssh/ssh_host_ecdsa_key not read: a file that holds credentials",
		"File /etc/ssh/ssh_host_rsa_key not read: a file that holds credentials",
	}
	if !slices.Equal(got, want) {
		t.Errorf("errors = %q, want %q", got, want)
	}
}

func TestUnreadableFactStillRecords(t *testing.T) {
	h := newHarness(t)
	facts := testutil.DropFact(testutil.DebianFacts("web-07"), discovery.FactKernelRunning)
	h.host("web-07", fake.Response{Stdout: testutil.Stream{Facts: facts, Errors: [][2]string{{"kernel.running", "uname failed"}}}.Bytes()})
	got := h.discover(t, []targets.Target{target("web-07", nil)})
	if got[0].Result != "partial" || got[0].Generation != 0 {
		t.Fatalf("result = %+v, want partial with generation 0", got[0])
	}
	g, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != store.StatusPartial {
		t.Errorf("generation status = %q, want partial", g.Status)
	}
}

func TestTimeoutsArePartial(t *testing.T) {
	tests := []struct {
		name     string
		timeouts connector.Timeouts
		phase    string
	}{
		// The script's own run is bounded by the pass; the command timeout
		// limits each step inside it (TestStepTimeoutInScript).
		{"pass", connector.Timeouts{Command: 5 * time.Second, Pass: 30 * time.Millisecond}, "pass timeout"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.host("slow", fake.Response{Stdout: testutil.Stream{Facts: testutil.DebianFacts("slow")}.Bytes(), Delay: 2 * time.Second})
			tg := target("slow", nil)
			tg.Connector.Timeouts = tt.timeouts.WithDefaults()
			got := h.discover(t, []targets.Target{tg})
			if got[0].Result != "partial" || got[0].Generation != -1 {
				t.Fatalf("result = %+v, want partial without generation", got[0])
			}
			hist, err := h.eng.History(t.Context(), "slow", true)
			if err != nil {
				t.Fatal(err)
			}
			if errs := hist.Passes[0].Errors; len(errs) != 1 || !strings.Contains(errs[0].Message, tt.phase) {
				t.Errorf("pass errors = %+v, want a %s", errs, tt.phase)
			}
		})
	}
}

// stubRekeyer pins whatever fingerprint it is given.
type stubRekeyer struct{}

func (stubRekeyer) Rekey(_ context.Context, _ connector.Target, fp string) (connector.HostKey, error) {
	return connector.HostKey{Type: "ssh-ed25519", Fingerprint: fp, NewlyPinned: true}, nil
}

// TestHostKeyChangedCondition: a changed host key leaves a HostKeyChanged
// condition on the target, which keeps the time of the first refusal and
// goes away when the pinned key is presented again or the new key is
// pinned. An unknown key, on first contact, raises nothing.
func TestHostKeyChangedCondition(t *testing.T) {
	presented := connector.HostKey{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("new")}
	changed := &connector.ChangedHostKeyError{Address: "10.0.0.1:22", Presented: presented, KnownHosts: "known_hosts",
		Pinned: []connector.HostKey{{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("old")}}}
	facts := testutil.DebianFacts("web-07")
	ts := []targets.Target{target("web-07", nil)}
	conditions := func(t *testing.T, h *harness) []v1alpha1.Condition {
		t.Helper()
		tgt, err := h.eng.GetTarget(t.Context(), "web-07")
		if err != nil {
			t.Fatal(err)
		}
		return tgt.Status.Conditions
	}
	refused := func(t *testing.T) *harness {
		t.Helper()
		h := newHarness(t)
		h.host("web-07", ok(facts))
		h.discover(t, ts)
		h.fake.Add("web-07", fake.Host{OpenErr: changed})
		h.discover(t, ts)
		conds := conditions(t, h)
		if len(conds) != 1 || conds[0].Type != v1alpha1.ConditionHostKeyChanged {
			t.Fatalf("conditions = %+v, want HostKeyChanged", conds)
		}
		if want := "lemano target rekey web-07 --fingerprint " + presented.Fingerprint; !strings.Contains(conds[0].Message, want) {
			t.Errorf("message = %q, want it to name %q", conds[0].Message, want)
		}
		return h
	}

	t.Run("kept while refused, cleared by the pinned key", func(t *testing.T) {
		h := refused(t)
		first := conditions(t, h)[0].LastTransitionTime
		h.discover(t, ts)
		if again := conditions(t, h); len(again) != 1 || !again[0].LastTransitionTime.Equal(first) {
			t.Errorf("after a second refusal: conditions = %+v, want the first refusal's time %s", again, first)
		}
		h.host("web-07", ok(facts))
		if got := h.discover(t, ts); got[0].Result != "unchanged" {
			t.Fatalf("pass with the pinned key: %+v", got[0])
		}
		if conds := conditions(t, h); len(conds) != 0 {
			t.Errorf("conditions after a pass with the pinned key = %+v, want none", conds)
		}
	})

	t.Run("cleared by rekey", func(t *testing.T) {
		h := refused(t)
		h.eng.rekeyer = stubRekeyer{}
		if _, err := h.eng.RekeyTarget(t.Context(), TargetFromFile(ts[0]), presented.Fingerprint, ""); err != nil {
			t.Fatal(err)
		}
		if conds := conditions(t, h); len(conds) != 0 {
			t.Errorf("conditions after rekey = %+v, want none", conds)
		}
	})

	t.Run("unknown key raises nothing", func(t *testing.T) {
		h := newHarness(t)
		h.fake.Add("web-07", fake.Host{OpenErr: &connector.UnknownHostKeyError{Address: "10.0.0.1:22", Presented: presented, KnownHosts: "known_hosts"}})
		h.discover(t, ts)
		if conds := conditions(t, h); len(conds) != 0 {
			t.Errorf("conditions after an unknown key = %+v, want none", conds)
		}
		hist, err := h.eng.History(t.Context(), "web-07", true)
		if err != nil {
			t.Fatal(err)
		}
		if len(hist.Passes) != 1 || len(hist.BlindWindows) != 0 {
			t.Errorf("history: %d passes, blind windows %+v; want the refused pass listed and no window", len(hist.Passes), hist.BlindWindows)
		}
	})
}

func TestUnreachableAndBlindWindow(t *testing.T) {
	h := newHarness(t)
	clock := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	h.eng.now = func() time.Time { return clock }
	later := func(d time.Duration) { clock = clock.Add(d) }
	facts := testutil.DebianFacts("web-07")
	ts := []targets.Target{target("web-07", nil)}
	h.host("web-07", ok(facts))
	h.discover(t, ts)
	down := &connector.UnreachableError{Address: "10.0.0.1:22", Err: errors.New("connection refused")}
	h.fake.Add("web-07", fake.Host{OpenErr: down})
	for range 2 {
		later(time.Hour)
		got := h.discover(t, ts)
		if got[0].Result != "unreachable" || got[0].Reason != string(v1alpha1.ReasonUnreachable) {
			t.Fatalf("result = %+v, want unreachable", got[0])
		}
	}
	later(time.Hour)
	h.host("web-07", ok(facts))
	h.discover(t, ts)
	history := func() *v1alpha1.History {
		t.Helper()
		hist, err := h.eng.History(t.Context(), "web-07", true)
		if err != nil {
			t.Fatal(err)
		}
		return hist
	}
	hist := history()
	if hist.Interval != "1h0m0s" {
		t.Errorf("interval = %q, want the default hour", hist.Interval)
	}
	if len(hist.BlindWindows) != 1 {
		t.Fatalf("blind windows = %+v, want the closed one", hist.BlindWindows)
	}
	closed := hist.BlindWindows[0]
	if closed.UnreachablePasses != 2 || closed.To == nil || !closed.To.Equal(hist.Passes[3].StartedAt) {
		t.Errorf("first window = %+v, want 2 passes ending at pass 3", closed)
	}

	// One unreachable pass an hour after the last success is one missed
	// interval: no window yet.
	later(time.Hour)
	h.fake.Add("web-07", fake.Host{OpenErr: down})
	h.discover(t, ts)
	if hist := history(); len(hist.BlindWindows) != 1 {
		t.Errorf("blind windows after one missed interval = %+v, want only the closed one", hist.BlindWindows)
	}

	// Three hours of silence is more than two intervals: the window opens,
	// whether or not passes ran in it.
	later(2 * time.Hour)
	hist = history()
	if len(hist.BlindWindows) != 2 {
		t.Fatalf("blind windows = %+v, want 2", hist.BlindWindows)
	}
	if open := hist.BlindWindows[1]; open.UnreachablePasses != 1 || open.To != nil {
		t.Errorf("second window = %+v, want 1 pass, still open", open)
	}
}

func TestBlindWindowFollowsTheInterval(t *testing.T) {
	h := newHarness(t)
	clock := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	h.eng.now = func() time.Time { return clock }
	tg := target("web-07", nil)
	tg.Discovery.Interval = 5 * time.Minute
	h.host("web-07", ok(testutil.DebianFacts("web-07")))
	h.discover(t, []targets.Target{tg})

	blind := func() []v1alpha1.BlindWindow {
		t.Helper()
		hist, err := h.eng.History(t.Context(), "web-07", true)
		if err != nil {
			t.Fatal(err)
		}
		if hist.Interval != "5m0s" {
			t.Errorf("interval = %q, want the target's 5m", hist.Interval)
		}
		return hist.BlindWindows
	}
	clock = clock.Add(10 * time.Minute)
	if w := blind(); len(w) != 0 {
		t.Errorf("windows after exactly two intervals = %+v, want none", w)
	}
	clock = clock.Add(time.Minute)
	if w := blind(); len(w) != 1 || w[0].To != nil || w[0].UnreachablePasses != 0 {
		t.Errorf("windows after more than two intervals = %+v, want one open window with no pass in it", w)
	}
}

func TestHostKeyRefusals(t *testing.T) {
	presented := connector.HostKey{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("new")}
	tests := []struct {
		name   string
		err    error
		reason v1alpha1.Reason
	}{
		{"unknown", &connector.UnknownHostKeyError{Address: "10.0.0.1:22", Presented: presented, KnownHosts: "known_hosts"}, v1alpha1.ReasonHostKeyUnknown},
		{"changed", &connector.ChangedHostKeyError{Address: "10.0.0.1:22", Presented: presented, KnownHosts: "known_hosts",
			Pinned: []connector.HostKey{{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("old")}}}, v1alpha1.ReasonHostKeyChanged},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t)
			h.fake.Add("web-07", fake.Host{OpenErr: tt.err})
			resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: []targets.Target{target("web-07", nil)}})
			if err != nil {
				t.Fatal(err)
			}
			r := resp.Results[0]
			if r.Error == nil || r.Error.Reason != tt.reason || r.Error.HostKey == nil || r.Error.HostKey.Fingerprint != presented.Fingerprint {
				t.Fatalf("error = %+v, want %s with the presented key", r.Error, tt.reason)
			}
			if r.Result != v1alpha1.PassUnreachable {
				t.Errorf("result = %q, want unreachable", r.Result)
			}
		})
	}
}

func TestIdentityChangedThenConfirmed(t *testing.T) {
	h := newHarness(t)
	facts := testutil.DebianFacts("web-07")
	const newID = "6c1f4a2e-9b3d-4e5f-a1b2-c3d4e5f60718"
	reinstalled := testutil.SetFact(facts, discovery.FactMachineAppID, newID)
	h.host("web-07", ok(facts), ok(reinstalled), ok(reinstalled), ok(reinstalled))
	ts := []targets.Target{target("web-07", nil)}
	h.discover(t, ts)

	for range 2 {
		got := h.discover(t, ts)
		if got[0].Result != "changed" || got[0].Generation != -1 || got[0].Reason != string(v1alpha1.ReasonIdentityChanged) {
			t.Fatalf("result = %+v, want changed, no generation, IdentityChanged", got[0])
		}
	}
	tgt, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if len(tgt.Status.Conditions) != 1 || tgt.Status.Conditions[0].Type != v1alpha1.ConditionIdentityChanged {
		t.Fatalf("conditions = %+v, want IdentityChanged", tgt.Status.Conditions)
	}

	resp, err := h.eng.ConfirmIdentity(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Previous != testutil.MachineAppID || resp.Current != newID {
		t.Errorf("confirm = %+v", resp)
	}
	if _, err := h.eng.ConfirmIdentity(t.Context(), "web-07"); !errors.Is(err, ErrNotFound) {
		t.Errorf("second confirm: err = %v, want ErrNotFound", err)
	}

	got := h.discover(t, ts)
	if got[0].Result != "changed" || got[0].Generation != 1 || got[0].Reason != "" {
		t.Fatalf("after confirmation = %+v, want generation 1", got[0])
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if s := hist.Generations[1].Summary; !strings.HasPrefix(s, "new machine identity") {
		t.Errorf("summary = %q", s)
	}
	tgt, err = h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if len(tgt.Status.Conditions) != 0 || tgt.Status.Identity.MachineAppID != newID {
		t.Errorf("after: conditions %+v, identity %+v", tgt.Status.Conditions, tgt.Status.Identity)
	}
}

// The raw machine ID and boot ID, sent by hosts without systemd-id128,
// never reach the store or the logs.
func TestRawIDsNeverStored(t *testing.T) {
	h := newHarness(t)
	const rawMachine = "b08dfa6083e7567a1921a715000001fb"
	const rawBoot = "9f0e1d2c3b4a59687766554433221100"
	facts := testutil.DropFact(testutil.DropFact(testutil.DebianFacts("old"), discovery.FactMachineAppID), discovery.FactBootAppID)
	facts = append(facts, testutil.Fact{Name: "machineIdRaw", Value: rawMachine}, testutil.Fact{Name: "bootIdRaw", Value: rawBoot})
	h.host("old", ok(facts))
	got := h.discover(t, []targets.Target{target("old", nil)})
	if got[0].Result != "changed" {
		t.Fatalf("result = %+v", got[0])
	}
	all := append(h.storeBytes(t), h.logs.String()...)
	for _, raw := range []string{rawMachine, rawBoot, strings.ToUpper(rawMachine)} {
		if bytes.Contains(all, []byte(raw)) {
			t.Errorf("raw ID %s found in the store or the logs", raw)
		}
	}
	tgt, err := h.eng.GetTarget(t.Context(), "old")
	if err != nil {
		t.Fatal(err)
	}
	if id := tgt.Status.Identity.MachineAppID; id == "" || strings.Contains(id, rawMachine[:8]) {
		t.Errorf("machine identity = %q, want the derived ID", id)
	}
}

func TestLockHeldFailsAtOnce(t *testing.T) {
	h := newHarness(t)
	h.host("a", ok(testutil.DebianFacts("a")))
	h.host("b", ok(testutil.DebianFacts("b")))
	held, err := h.locker.Acquire(t.Context(), "a", "discover")
	if err != nil {
		t.Fatal(err)
	}
	ts := []targets.Target{target("a", nil), target("b", nil)}
	start := time.Now()
	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: ts})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("discover waited for the lock")
	}
	a, b := resp.Results[0], resp.Results[1]
	if a.Error == nil || a.Error.Reason != v1alpha1.ReasonLockHeld || a.Error.Holder == nil || a.Error.Holder.User != "tester" || a.PassID != "" {
		t.Errorf("a = %+v, want LockHeld naming the holder and no pass", a)
	}
	if !strings.Contains(a.Error.Message, "tester@workstation") {
		t.Errorf("message %q does not name the holder", a.Error.Message)
	}
	if b.Error != nil || b.Result != v1alpha1.PassChanged {
		t.Errorf("b = %+v, want changed", b)
	}
	if err := held.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentDiscoverOneWins(t *testing.T) {
	h := newHarness(t)
	slow := ok(testutil.DebianFacts("a"))
	slow.Delay = 300 * time.Millisecond
	h.host("a", slow, slow)
	ts := []targets.Target{target("a", nil)}
	var wg sync.WaitGroup
	results := make([]v1alpha1.DiscoverResult, 2)
	for i := range 2 {
		wg.Go(func() {
			if i == 1 {
				time.Sleep(50 * time.Millisecond)
			}
			resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: ts})
			if err != nil {
				t.Error(err)
				return
			}
			results[i] = resp.Results[0]
		})
	}
	wg.Wait()
	if results[0].Error != nil || results[0].Result != v1alpha1.PassChanged {
		t.Errorf("first = %+v, want changed", results[0])
	}
	if results[1].Error == nil || results[1].Error.Reason != v1alpha1.ReasonLockHeld {
		t.Errorf("second = %+v, want LockHeld", results[1])
	}
}

func TestUnlock(t *testing.T) {
	h := newHarness(t)
	if _, err := h.locker.Acquire(t.Context(), "a", "discover"); err != nil {
		t.Fatal(err)
	}
	resp, err := h.eng.Unlock(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Holder.Command != "discover" || resp.Holder.PID != 4242 {
		t.Errorf("holder = %+v", resp.Holder)
	}
	_, err = h.eng.Unlock(t.Context(), "a")
	if !errors.Is(err, ErrNotLocked) || APIError(err).Reason != v1alpha1.ReasonNotLocked {
		t.Errorf("second unlock: err = %v, want NotLocked", err)
	}
	h.host("a", ok(testutil.DebianFacts("a")))
	if got := h.discover(t, []targets.Target{target("a", nil)}); got[0].Result != "changed" {
		t.Errorf("after unlock = %+v", got[0])
	}
}

// countingConnector records how many sessions are open at once.
type countingConnector struct {
	connector.Connector
	open, peak atomic.Int32
}

func (c *countingConnector) Open(ctx context.Context, t connector.Target) (connector.Session, error) {
	s, err := c.Connector.Open(ctx, t)
	if err != nil {
		return nil, err
	}
	n := c.open.Add(1)
	for {
		p := c.peak.Load()
		if n <= p || c.peak.CompareAndSwap(p, n) {
			break
		}
	}
	return &countedSession{Session: s, c: c}, nil
}

type countedSession struct {
	connector.Session
	c    *countingConnector
	once sync.Once
}

func (s *countedSession) Close() error {
	s.once.Do(func() { s.c.open.Add(-1) })
	return s.Session.Close()
}

func TestParallelIsBounded(t *testing.T) {
	h := newHarness(t)
	counter := &countingConnector{Connector: testutil.WithPassIDs(h.fake)}
	h.eng.connect = func(bool) (connector.Connector, error) { return counter, nil }
	var ts []targets.Target
	for _, n := range []string{"t1", "t2", "t3", "t4", "t5", "t6", "t7"} {
		r := ok(testutil.DebianFacts(n))
		r.Delay = 40 * time.Millisecond
		h.host(n, r)
		ts = append(ts, target(n, nil))
	}
	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: ts, Parallel: 3})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range resp.Results {
		if r.Target != ts[i].Name || r.Result != v1alpha1.PassChanged {
			t.Errorf("result %d = %+v", i, r)
		}
	}
	if p := counter.peak.Load(); p > 3 || p < 2 {
		t.Errorf("peak concurrent sessions = %d, want at most 3 (and parallel work)", p)
	}
}

func TestSelection(t *testing.T) {
	h := newHarness(t)
	h.host("web", ok(testutil.DebianFacts("web")), ok(testutil.DebianFacts("web")))
	h.host("db", ok(testutil.DebianFacts("db")))
	ts := []targets.Target{target("web", map[string]string{"role": "web"}), target("db", map[string]string{"role": "db"})}
	sel, err := targets.ParseSelector("role=web")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: ts, Selector: sel})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 1 || resp.Results[0].Target != "web" {
		t.Fatalf("results = %+v, want web only", resp.Results)
	}
	// Derived labels select once a pass has seen the target.
	sel, _ = targets.ParseSelector("family=debian")
	resp, err = h.eng.Discover(t.Context(), DiscoverInput{Targets: ts, Selector: sel})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 1 || resp.Results[0].Target != "web" {
		t.Errorf("derived selection = %+v, want web only", resp.Results)
	}
	list, err := h.eng.GetTargets(t.Context(), sel)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Metadata.Name != "web" {
		t.Errorf("target list = %+v", list.Items)
	}

	_, err = h.eng.Discover(t.Context(), DiscoverInput{Targets: ts, Names: []string{"nope"}})
	if APIError(err).Reason != v1alpha1.ReasonNotFound {
		t.Errorf("unknown name: err = %v, want NotFound", err)
	}
	_, err = h.eng.Discover(t.Context(), DiscoverInput{Targets: ts, Names: []string{"web"}, Selector: sel})
	if APIError(err).Reason != v1alpha1.ReasonInvalid {
		t.Errorf("names and selector: err = %v, want Invalid", err)
	}
}

func TestVerifyFindsTamperedGeneration(t *testing.T) {
	h := newHarness(t)
	facts := testutil.DebianFacts("web-07")
	h.host("web-07", ok(facts), ok(testutil.SetFact(facts, discovery.FactHostname, "web-08")))
	ts := []targets.Target{target("web-07", nil)}
	h.discover(t, ts)
	h.discover(t, ts)

	res, err := h.eng.Verify(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Generations != 2 {
		t.Fatalf("untampered = %+v, want OK with 2 generations", res)
	}

	db, err := sql.Open("sqlite", h.store.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	// One byte of generation 0's stored JSON: "web-07" becomes "web-17".
	if _, err := db.ExecContext(t.Context(),
		`UPDATE generations SET document = replace(document, '"hostname":"web-07"', '"hostname":"web-17"') WHERE target = 'web-07' AND seq = 0`); err != nil {
		t.Fatal(err)
	}
	res, err = h.eng.Verify(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Break == nil || res.Break.Seq != 0 || res.Break.Kind != string(store.BreakHashMismatch) {
		t.Errorf("tampered = %+v (break %+v), want a hash mismatch at generation 0", res, res.Break)
	}
	if _, err := h.eng.Verify(t.Context(), "unknown"); APIError(err).Reason != v1alpha1.ReasonNotFound {
		t.Errorf("unknown target: err = %v, want NotFound", err)
	}
}

func TestDiffObjects(t *testing.T) {
	a := map[string]string{"File//etc/hosts": "h1", "Package/nginx": "p1", "Service/ssh": "s1"}
	b := map[string]string{"File//etc/hosts": "h2", "Package/nginx": "p1", "User/deploy": "u1"}
	got := diffObjects(a, b)
	want := v1alpha1.ObjectDiff{Added: []string{"User/deploy"}, Removed: []string{"Service/ssh"}, Changed: []string{"File//etc/hosts"}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("diffObjects (-want +got):\n%s", diff)
	}
	if got := diffObjects(map[string]string{}, map[string]string{}); len(got.Added)+len(got.Removed)+len(got.Changed) != 0 {
		t.Errorf("empty maps: %+v", got)
	}
}

func TestBlindWindows(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 11, 4, 9, m, 0, 0, time.UTC) }
	// Passes start every 10 minutes and last one; the interval is 10, so a
	// window needs more than 20 minutes between a pass that reached the
	// target and the next one.
	const interval = 10 * time.Minute
	ps := func(results ...store.PassResult) []store.Pass {
		var out []store.Pass
		for i, r := range results {
			out = append(out, store.Pass{StartedAt: at(i * 10), Duration: time.Minute, Result: r})
		}
		return out
	}
	tm := func(m int) *time.Time { v := at(m); return &v }
	tests := []struct {
		name   string
		passes []store.Pass
		now    time.Time
		want   []v1alpha1.BlindWindow
	}{
		{"none", ps(store.PassChanged, store.PassUnchanged), at(15), []v1alpha1.BlindWindow{}},
		{"one missed pass is not a window", ps(store.PassChanged, store.PassUnreachable, store.PassUnchanged), at(25), []v1alpha1.BlindWindow{}},
		{"closed", ps(store.PassChanged, store.PassUnreachable, store.PassUnreachable, store.PassUnchanged), at(35),
			[]v1alpha1.BlindWindow{{From: at(1), To: tm(30), UnreachablePasses: 2}}},
		{"not yet seen", ps(store.PassUnreachable, store.PassPartial), at(15), []v1alpha1.BlindWindow{}},
		{"never seen", ps(store.PassUnreachable, store.PassUnreachable, store.PassUnreachable), at(90), []v1alpha1.BlindWindow{}},
		{"seen after a refused start", ps(store.PassUnreachable, store.PassChanged, store.PassUnreachable, store.PassUnreachable, store.PassUnchanged), at(45),
			[]v1alpha1.BlindWindow{{From: at(11), To: tm(40), UnreachablePasses: 2}}},
		{"open", ps(store.PassUnchanged, store.PassUnreachable), at(30),
			[]v1alpha1.BlindWindow{{From: at(1), UnreachablePasses: 1}}},
		{"not open yet", ps(store.PassUnchanged, store.PassUnreachable), at(20), []v1alpha1.BlindWindow{}},
		{"silence with no pass at all", ps(store.PassUnchanged), at(40),
			[]v1alpha1.BlindWindow{{From: at(1)}}},
		{"a partial pass reached the target", ps(store.PassChanged, store.PassPartial), at(20), []v1alpha1.BlindWindow{}},
		{"unreachable passes before the first success do not count in the window",
			ps(store.PassUnreachable, store.PassUnreachable, store.PassChanged, store.PassUnreachable, store.PassUnreachable, store.PassUnchanged), at(60),
			[]v1alpha1.BlindWindow{{From: at(21), To: tm(50), UnreachablePasses: 2}}},
	}
	// A pass interrupted before the host answered is partial and never
	// saw the host.
	interrupted := ps(store.PassChanged, store.PassPartial, store.PassPartial)
	for i := 1; i < len(interrupted); i++ {
		interrupted[i].Errors = []store.PassError{{Kind: "connector", Scope: "connect", Message: "context canceled"}}
	}
	tests = append(tests, struct {
		name   string
		passes []store.Pass
		now    time.Time
		want   []v1alpha1.BlindWindow
	}{"an interrupted connect did not see the host", interrupted, at(30), []v1alpha1.BlindWindow{{From: at(1)}}})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, blindWindows(tt.passes, interval, tt.now)); diff != "" {
				t.Errorf("blindWindows (-want +got):\n%s", diff)
			}
		})
	}
}

func TestOverdueSlack(t *testing.T) {
	for _, tt := range []struct{ interval, want time.Duration }{
		{time.Minute, 30 * time.Second},
		{10 * time.Minute, 5 * time.Minute},
		{time.Hour, 10 * time.Minute},
		{24 * time.Hour, 10 * time.Minute},
	} {
		if got := overdueSlack(tt.interval); got != tt.want {
			t.Errorf("overdueSlack(%v) = %v, want %v", tt.interval, got, tt.want)
		}
	}
}

func TestSealedDataDamageIsIntegrity(t *testing.T) {
	for _, err := range []error{crypto.ErrAuthFailed, crypto.ErrTruncated, crypto.ErrMalformed, crypto.ErrUnsupportedVersion} {
		if got := APIError(fmt.Errorf("read blob: %w", err)).Reason; got != v1alpha1.ReasonIntegrity {
			t.Errorf("%v: reason %s, want %s", err, got, v1alpha1.ReasonIntegrity)
		}
	}
	if got := APIError(crypto.ErrWrongKey).Reason; got != v1alpha1.ReasonKey {
		t.Errorf("wrong key: reason %s, want %s", got, v1alpha1.ReasonKey)
	}
}

func TestValidateDocumentRejectsIncomplete(t *testing.T) {
	d := &discovery.Document{
		Format: 1, PassID: "pass-1", Target: "x", Result: discovery.ResultComplete,
		Script: discovery.Script{Wire: 1, Version: "0.1.0"}, Privilege: discovery.PrivilegeRoot,
		Facts:   discovery.Facts{HostKeySHA256: testutil.Fingerprint("x"), Family: discovery.FamilyDebian},
		Objects: []discovery.Object{}, Errors: []discovery.Error{},
	}
	err := validateDocument(d)
	if err == nil || !strings.Contains(err.Error(), "does not match its schema") {
		t.Errorf("err = %v, want a schema failure", err)
	}
}

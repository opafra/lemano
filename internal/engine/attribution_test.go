// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/testutil"
)

// fakeClock is the engine's clock in these tests, moved by hand.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func evidenceResponse(hostNow time.Time, journal string) fake.Response {
	return fake.Response{Stdout: testutil.Stream{Contents: []testutil.Content{
		{Path: "clock", Data: []byte(strconv.FormatInt(hostNow.Unix(), 10) + "\n+0000\n")},
		{Path: "journal", Data: []byte(journal)},
	}}.Bytes()}
}

// journalLine is a sudo message as journalctl -o short-unix prints it.
func journalLine(at time.Time, msg string) string {
	return strconv.FormatInt(at.Unix(), 10) + ".000001 web-07 sudo[42]:   " + msg + "\n"
}

func attributions(t *testing.T, h *harness, seq int64) map[string]v1alpha1.Attribution {
	t.Helper()
	g, err := h.store.Generation(t.Context(), "web-07", seq)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]v1alpha1.Attribution{}
	for _, raw := range g.Attribution {
		var a v1alpha1.Attribution
		if err := json.Unmarshal(raw, &a); err != nil {
			t.Fatal(err)
		}
		out[a.ID] = a
	}
	return out
}

// TestAttributionLostProgram: a sudo message whose program the journal
// lost (sudo exited before journald stored it) attributes a change when
// the user it names is the one who sent it, and only then.
func TestAttributionLostProgram(t *testing.T) {
	h := newBuiltinHarness(t)
	clock := &fakeClock{t: time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC)}
	h.eng.now = clock.now
	first, second := clock.t, clock.t.Add(10*time.Minute)
	at := first.Add(5 * time.Minute)
	entry := func(uid, msg string) string {
		return "__REALTIME_TIMESTAMP=" + strconv.FormatInt(at.UnixMicro(), 10) + "\nMESSAGE=" + msg + "\n_UID=" + uid + "\n\n"
	}
	journalSudo := entry("1001", "alice : PWD=/etc ; USER=root ; COMMAND=/usr/bin/sed -i s/1/2/ /etc/app.conf") +
		entry("1001", "root : PWD=/etc ; USER=root ; COMMAND=/usr/bin/tee /etc/other.conf")
	alice := testutil.Object{Kind: "User", ID: "alice", Fields: [][2]string{
		{"uid", "1001"}, {"gid", "1001"}, {"home", "/home/alice"}, {"shell", "/bin/sh"}, {"system", "false"},
	}}
	v1, v2 := []byte("level=1\n"), []byte("level=2\n")
	h.host("web-07",
		inventory(alice, builtinFile("/etc/app.conf", v1), builtinFile("/etc/other.conf", v1)),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v1}, testutil.Content{Path: "/etc/other.conf", Data: v1}),
		inventory(alice, builtinFile("/etc/app.conf", v2), builtinFile("/etc/other.conf", v2)),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v2}, testutil.Content{Path: "/etc/other.conf", Data: v2}),
		fake.Response{Stdout: testutil.Stream{Contents: []testutil.Content{
			{Path: "clock", Data: []byte(strconv.FormatInt(second.Unix(), 10) + "\n+0000\n")},
			{Path: "journal-sudo", Data: []byte(journalSudo)},
		}}.Bytes()},
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	clock.t = second
	if r := h.discoverFull(t, tg); r.Generation == nil || *r.Generation != 1 || len(r.Errors) != 0 {
		t.Fatalf("second pass = %+v", r)
	}
	got := attributions(t, h, 1)
	if a := got["File//etc/app.conf"]; a.Confidence != v1alpha1.ConfidenceEvidence || len(a.Evidence) != 1 || a.Evidence[0].User != "alice" {
		t.Errorf("app.conf = %+v, want alice's sudo command", a)
	}
	// Sent by alice, claimed for root: not taken.
	if a := got["File//etc/other.conf"]; a.Confidence != v1alpha1.ConfidenceUnknown {
		t.Errorf("other.conf = %+v, want unknown", a)
	}
}

// TestAttribution: a pass that finds changes reads the host's logs for the
// period since the previous pass and attributes each change. The host's
// clock runs two hours ahead of the engine's; a sudo command from before
// the previous pass is not used; command lines are kept only as keyed
// hashes.
func TestAttribution(t *testing.T) {
	h := newBuiltinHarness(t)
	clock := &fakeClock{t: time.Date(2026, 10, 26, 10, 0, 0, 0, time.UTC)}
	h.eng.now = clock.now
	ahead := 2 * time.Hour
	first, second := clock.t, clock.t.Add(10*time.Minute)

	v1, v2 := []byte("level=1\n"), []byte("level=2\n")
	journal := journalLine(first.Add(ahead).Add(-time.Minute), "alice : TTY=pts/0 ; PWD=/etc ; USER=root ; COMMAND=/usr/bin/vi hosts") +
		journalLine(first.Add(ahead).Add(5*time.Minute), "alice : TTY=pts/0 ; PWD=/etc ; USER=root ; COMMAND=/usr/bin/env TOKEN="+commandSecret+" /usr/bin/sed -i s/1/2/ app.conf") +
		journalLine(first.Add(ahead).Add(6*time.Minute), "alice : TTY=pts/0 ; PWD=/root ; USER=root ; COMMAND=/usr/sbin/sysctl -w vm.swappiness=10")
	hosts := []byte("127.0.0.1 localhost\n")
	h.host("web-07",
		inventory(builtinFile("/etc/app.conf", v1), builtinFile("/etc/hosts", hosts), sysctl("vm.swappiness", "60")),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v1}, testutil.Content{Path: "/etc/hosts", Data: hosts}),
		inventory(builtinFile("/etc/app.conf", v2), builtinFile("/etc/hosts", []byte("::1 localhost\n")), sysctl("vm.swappiness", "10")),
		contentResponse(testutil.Content{Path: "/etc/app.conf", Data: v2}, testutil.Content{Path: "/etc/hosts", Data: []byte("::1 localhost\n")}),
		evidenceResponse(second.Add(ahead), journal),
	)
	tg := target("web-07", nil)
	if r := h.discoverFull(t, tg); r.Generation == nil || *r.Generation != 0 {
		t.Fatalf("first pass = %+v", r)
	}
	if g, _ := h.store.Generation(t.Context(), "web-07", 0); len(g.Attribution) != 0 {
		t.Errorf("generation 0 has attributions: %s", g.Attribution)
	}
	clock.t = second
	r := h.discoverFull(t, tg)
	if r.Generation == nil || *r.Generation != 1 || len(r.Errors) != 0 {
		t.Fatalf("second pass = %+v", r)
	}
	got := attributions(t, h, 1)
	if len(got) != 3 {
		t.Fatalf("attributions = %+v, want one per changed object", got)
	}
	app := got["File//etc/app.conf"]
	if app.Confidence != v1alpha1.ConfidenceEvidence || app.DetectedBy != r.PassID || len(app.Evidence) != 1 {
		t.Fatalf("app.conf = %+v", app)
	}
	e := app.Evidence[0]
	if e.Source != "sudo" || e.User != "alice" || e.RunAs != "root" || e.Program != "/usr/bin/env" ||
		!strings.HasPrefix(e.Command, "hmac-sha256:") || !e.At.Equal(first.Add(ahead).Add(5*time.Minute).Add(time.Microsecond)) {
		t.Errorf("app.conf evidence = %+v", e)
	}
	if s := got["Sysctl/vm.swappiness"]; s.Confidence != v1alpha1.ConfidenceEvidence {
		t.Errorf("vm.swappiness = %+v, want evidence", s)
	}
	// Only a command from before the previous pass names /etc/hosts.
	if hs := got["File//etc/hosts"]; hs.Confidence != v1alpha1.ConfidenceUnknown || len(hs.Evidence) != 0 {
		t.Errorf("hosts = %+v, want unknown: its only evidence is older than the previous pass", hs)
	}
	if bytes.Contains(h.storeBytes(t), []byte(commandSecret)) {
		t.Error("the store holds a command line in clear")
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if g := hist.Generations[1]; g.Attribution == nil || *g.Attribution != (v1alpha1.AttributionCounts{Evidence: 2, Unknown: 1}) {
		t.Errorf("history attribution = %+v", g.Attribution)
	}
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Attribution) != 3 || d.Attribution[0].ID != "File//etc/app.conf" {
		t.Errorf("diff attribution = %+v", d.Attribution)
	}
	// The keyed hash of a command line stands for something not stored:
	// the diff names the field and never carries the hash.
	if ev := d.Attribution[0].Evidence[0]; ev.Command != "" || !slices.Equal(ev.Sensitive, []string{"command"}) {
		t.Errorf("diff evidence = %+v, want the command hidden and named sensitive", ev)
	}
	if shown, err := json.Marshal(d.Attribution); err != nil || strings.Contains(string(shown), "hmac-sha256:") || strings.Contains(string(shown), commandSecret) {
		t.Errorf("the diff shows a keyed hash or a secret (%v): %s", err, shown)
	}
	// A command line that does not look like it holds a secret is shown as
	// logged; the one with a token is not, whatever the store keeps.
	for _, a := range d.Attribution {
		if a.ID != "Sysctl/vm.swappiness" {
			continue
		}
		if ev := a.Evidence[0]; ev.CommandLine != "/usr/sbin/sysctl -w vm.swappiness=10" || len(ev.Sensitive) != 0 {
			t.Errorf("sysctl evidence = %+v, want its command line shown", ev)
		}
	}
	if d, err = h.eng.Diff(t.Context(), "web-07", 1, 0, DiffOptions{}); err != nil || len(d.Attribution) != 0 {
		t.Errorf("diff 1 0 attribution = %+v, %v: a diff backwards lists none", d.Attribution, err)
	}
}

// TestAttributionNeedsRoot: on a target that runs without root on
// purpose, the logs that need root are a gap like any other: expected,
// the pass complete, the changes unknown.
func TestAttributionNeedsRoot(t *testing.T) {
	h := newBuiltinHarness(t)
	v1, v2 := []byte("a\n"), []byte("b\n")
	h.host("web-07",
		fake.Response{Stdout: testutil.Stream{Facts: testutil.DebianFacts("web-07"), Objects: []testutil.Object{builtinFile("/etc/app.conf", v1)}}.Bytes(), Privilege: "user"},
		fake.Response{Stdout: testutil.Stream{Contents: []testutil.Content{{Path: "/etc/app.conf", Data: v1}}}.Bytes(), Privilege: "user"},
		fake.Response{Stdout: testutil.Stream{Facts: testutil.DebianFacts("web-07"), Objects: []testutil.Object{builtinFile("/etc/app.conf", v2)}}.Bytes(), Privilege: "user"},
		fake.Response{Stdout: testutil.Stream{Contents: []testutil.Content{{Path: "/etc/app.conf", Data: v2}}}.Bytes(), Privilege: "user"},
		fake.Response{Stdout: testutil.Stream{
			Contents:   []testutil.Content{{Path: "clock", Data: []byte(strconv.FormatInt(time.Now().Unix(), 10) + "\n+0000\n")}},
			KindErrors: []testutil.KindError{{Kind: discovery.EvidenceKind, Scope: "journal", Message: "permission denied"}},
		}.Bytes(), Privilege: "user"},
	)
	tg := target("web-07", nil)
	tg.Connector.Privilege = "user"
	h.discoverFull(t, tg)
	r := h.discoverFull(t, tg)
	if r.Result != "changed" || r.Generation == nil {
		t.Fatalf("second pass = %+v, want changed", r)
	}
	if len(r.Errors) != 1 || !r.Errors[0].Expected || r.Errors[0].Kind != discovery.EvidenceKind {
		t.Errorf("errors = %+v, want the journal skipped (needs root)", r.Errors)
	}
	if a := attributions(t, h, 1)["File//etc/app.conf"]; a.Confidence != v1alpha1.ConfidenceUnknown {
		t.Errorf("attribution = %+v, want unknown", a)
	}
}

// TestDnfAttribution: a package installed with dnf is attributed to the
// transaction, with its user and its command line sealed.
func TestDnfAttribution(t *testing.T) {
	main, wal := dnfHistory(t)
	data := fake.Response{Stdout: testutil.Stream{Contents: []testutil.Content{
		{Path: "data:" + discovery.DnfHistoryPath, Data: main},
		{Path: "data:" + discovery.DnfHistoryWAL, Data: wal},
	}}.Bytes()}
	h := newBuiltinHarness(t)
	clock := &fakeClock{t: time.Unix(1500, 0).UTC()}
	h.eng.now = clock.now
	h.host("web-07",
		rockyInventory(rpmPackage("bash", "x86_64")), data,
		rockyInventory(rpmPackage("bash", "x86_64"), rpmPackage("cronie", "x86_64"), rpmPackage("cronie-anacron", "x86_64")), data,
		evidenceResponse(time.Unix(2100, 0), ""),
	)
	h.discoverFull(t, target("web-07", nil))
	clock.t = time.Unix(2100, 0).UTC()
	if r := h.discoverFull(t, target("web-07", nil)); r.Generation == nil || *r.Generation != 1 {
		t.Fatalf("second pass = %+v", r)
	}
	got := attributions(t, h, 1)["Package/cronie"]
	if got.Confidence != v1alpha1.ConfidencePackage || len(got.Evidence) != 1 {
		t.Fatalf("cronie = %+v", got)
	}
	e := got.Evidence[0]
	if e.Source != "dnf" || e.Action != "install" || e.UID == nil || *e.UID != 0 || !strings.HasPrefix(e.Command, "hmac-sha256:") || !e.At.Equal(time.Unix(2002, 0)) {
		t.Errorf("evidence = %+v", e)
	}
	if bytes.Contains(h.storeBytes(t), []byte(commandSecret)) {
		t.Error("the store holds dnf's command line in clear")
	}
}

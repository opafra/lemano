// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

// summaryNow is the clock of the summary tests.
var summaryNow = time.Date(2026, 10, 27, 9, 15, 0, 0, time.UTC)

// sumTarget writes a target's generations and passes straight into the
// store, at the times a test gives, so that a summary's period, causes
// and reasons can be set exactly.
type sumTarget struct {
	t    *testing.T
	h    *harness
	name string
	uid  string
	objs map[string]string
	// digests are the stored records of objs.
	digests map[string]canonical.Digest
	pass    int
	facts   discovery.Facts
}

func newSumHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.eng.now = func() time.Time { return summaryNow }
	h.eng.loc = time.UTC
	return h
}

// sumTargetOf stores a target with the given interval and conditions.
func sumTargetOf(t *testing.T, h *harness, name string, interval time.Duration, conds ...condition) *sumTarget {
	t.Helper()
	tg := target(name, map[string]string{"role": "web"})
	tg.Discovery.Interval = interval
	spec, err := json.Marshal(apiTarget(tg))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := writeConditions(conds)
	if err != nil {
		t.Fatal(err)
	}
	st := &sumTarget{t: t, h: h, name: name, uid: newUID(), objs: map[string]string{},
		digests: map[string]canonical.Digest{}, facts: discovery.Facts{Hostname: name}}
	if err := h.store.PutTarget(t.Context(), store.Target{Name: name, Spec: spec, UID: st.uid, Conditions: raw}); err != nil {
		t.Fatal(err)
	}
	return st
}

// genOpts are what a stored generation records beyond its objects.
type genOpts struct {
	trigger     store.TriggerType
	attribution []v1alpha1.Attribution
	source      *int64
	changes     []store.Change
	trial       *store.Trial
	approval    string
	result      store.PassResult
	kindsFailed []string
	// firstCheck names the objects ("Kind/identity") this generation's
	// first full package check found as differing from their package.
	firstCheck []string
}

// gen writes the next generation at time at: the objects so far with
// set applied ("" removes one), and its pass. It returns its number.
func (s *sumTarget) gen(at time.Time, set map[string]string, o genOpts) int64 {
	s.t.Helper()
	ctx := s.t.Context()
	// Only the records that changed are stored again, in one transaction.
	var (
		ids     []string
		records []any
	)
	for id, v := range set {
		if v == "" {
			delete(s.objs, id)
			delete(s.digests, id)
			continue
		}
		s.objs[id] = v
		kind, ident, _ := strings.Cut(id, "/")
		ids = append(ids, id)
		records = append(records, map[string]any{
			"kind": kind, "kindVersion": "1.0.0", "id": ident, "status": map[string]any{"value": v},
		})
	}
	digests, err := s.h.store.PutObjects(ctx, records)
	if err != nil {
		s.t.Fatal(err)
	}
	for i, id := range ids {
		s.digests[id] = digests[i]
	}
	objects := maps.Clone(s.digests)
	facts, err := recordedFacts(s.facts)
	if err != nil {
		s.t.Fatal(err)
	}
	s.pass++
	passID := fmt.Sprintf("pass-%s-%d", s.name, s.pass)
	g := store.Generation{
		Target: s.name, TargetUID: s.uid, CreatedAt: at,
		Trigger: store.Trigger{Type: o.trigger}, Status: store.StatusComplete,
		Observation: &store.Observation{PassID: passID, StartedAt: at, FinishedAt: at, Facts: facts,
			KindsRead: []string{"File", "Package", "Sysctl"}, KindsFailed: o.kindsFailed},
		Objects: objects, Changes: o.changes, Trial: o.trial, Approval: o.approval,
	}
	if g.Trigger.Type == "" {
		g.Trigger.Type = store.TriggerDiscover
	}
	if len(o.firstCheck) > 0 {
		f := &store.FirstPackageCheck{}
		for _, id := range o.firstCheck {
			f.Differ = append(f.Differ, store.PackageFinding{Object: id, Record: s.digests[id]})
		}
		g.Observation.FirstPackageCheck = f
	}
	if o.source != nil {
		src, err := s.h.store.Generation(ctx, s.name, *o.source)
		if err != nil {
			s.t.Fatal(err)
		}
		g.Source = &store.Parent{Seq: src.Seq, Hash: src.Hash}
	}
	for _, a := range o.attribution {
		b, err := json.Marshal(a)
		if err != nil {
			s.t.Fatal(err)
		}
		g.Attribution = append(g.Attribution, b)
	}
	p := store.Pass{ID: passID, Target: s.name, StartedAt: at, Result: o.result, KindsFailed: o.kindsFailed}
	if p.Result == "" {
		p.Result = store.PassChanged
	}
	out, err := s.h.store.AppendGeneration(ctx, g, &p)
	if err != nil {
		s.t.Fatal(err)
	}
	return out.Seq
}

// passAt records a pass that wrote no generation.
func (s *sumTarget) passAt(at time.Time, result store.PassResult, kindsFailed ...string) {
	s.t.Helper()
	s.pass++
	p := store.Pass{ID: fmt.Sprintf("pass-%s-%d", s.name, s.pass), Target: s.name, StartedAt: at, Result: result, KindsFailed: kindsFailed}
	if err := s.h.store.RecordPass(s.t.Context(), p); err != nil {
		s.t.Fatal(err)
	}
}

func (h *harness) summary(t *testing.T, in SummaryInput) *v1alpha1.Summary {
	t.Helper()
	s, err := h.eng.Summary(t.Context(), in)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	return s
}

func targetOf(t *testing.T, s *v1alpha1.Summary, name string) v1alpha1.TargetSummary {
	t.Helper()
	for _, ts := range s.Targets {
		if ts.Name == name {
			return ts
		}
	}
	t.Fatalf("summary has no target %s", name)
	return v1alpha1.TargetSummary{}
}

func ago(d time.Duration) time.Time { return summaryNow.Add(-d) }

// A generation written exactly at the start of the period is before it:
// changes are counted from it. One written a minute later is in it.
func TestSummaryPeriodEdges(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web-07", time.Hour)
	web.gen(ago(30*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	web.gen(ago(24*time.Hour), map[string]string{"Sysctl/a": "2"}, genOpts{})
	web.gen(ago(24*time.Hour-time.Minute), map[string]string{"Sysctl/a": "3"}, genOpts{})
	web.passAt(ago(time.Minute), store.PassUnchanged)
	edge := sumTargetOf(t, h, "web-08", time.Hour)
	edge.gen(ago(48*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	edge.gen(ago(24*time.Hour), map[string]string{"Sysctl/a": "2"}, genOpts{})
	edge.passAt(ago(time.Minute), store.PassUnchanged)

	s := h.summary(t, SummaryInput{})
	got := targetOf(t, s, "web-07")
	if got.State != v1alpha1.SummaryChanged || *got.From != 1 || *got.To != 2 || len(got.Generations) != 1 || got.Generations[0].Seq != 2 {
		t.Errorf("web-07 = %+v, want changed from 1 to 2, generation 2 in the period", got)
	}
	if got.ObjectsChanged != 1 || !cmp.Equal(got.Actions, []string{"lemano diff web-07 1 2"}) {
		t.Errorf("web-07 objects changed %d, actions %q; want 1 and the diff of the period", got.ObjectsChanged, got.Actions)
	}
	if e := targetOf(t, s, "web-08"); e.State != v1alpha1.SummaryUnchanged || len(e.Generations) != 0 || *e.From != 1 || *e.To != 1 {
		t.Errorf("web-08 = %+v, want unchanged: its latest generation is at the start of the period", e)
	}
	if s.Since == nil || !s.Since.Equal(ago(24*time.Hour)) || !s.Until.Equal(summaryNow) || s.FormatVersion != "1.0" {
		t.Errorf("period %v to %v, format %q", s.Since, s.Until, s.FormatVersion)
	}
	if want := "2 servers since yesterday 09:15: 1 changed, 1 unchanged."; s.Headline != want {
		t.Errorf("headline = %q, want %q", s.Headline, want)
	}

	week := h.summary(t, SummaryInput{Since: "168h"})
	if e := targetOf(t, week, "web-08"); e.State != v1alpha1.SummaryChanged || *e.From != 0 || *e.To != 1 {
		t.Errorf("web-08 over a week = %+v, want changed from 0 to 1", e)
	}
}

// Package operations are grouped by the log that recorded them, other
// changes by who made them, and the rest is unknown. No command line
// reaches the summary.
func TestSummaryGroups(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web-07", time.Hour)
	base := map[string]string{"File//etc/hosts": "1", "File//etc/nginx/nginx.conf": "1"}
	for _, p := range []string{"bash", "curl", "libc6", "openssl"} {
		base["Package/"+p] = "1.0"
	}
	web.gen(ago(30*time.Hour), base, genOpts{})
	at := ago(2 * time.Hour)
	unattended := func(pkg string) v1alpha1.Attribution {
		return v1alpha1.Attribution{ID: "Package/" + pkg, DetectedBy: "pass-x", Confidence: v1alpha1.ConfidencePackage, Evidence: []v1alpha1.Evidence{
			{Source: "apt", At: at, Action: "upgrade", Package: pkg, Program: "/usr/bin/unattended-upgrade", Command: "hmac-sha256:aaaa"},
			{Source: "dpkg", At: at.Add(time.Second), Action: "upgrade", Package: pkg},
		}}
	}
	web.gen(ago(time.Hour), map[string]string{
		"Package/bash": "1.1", "Package/curl": "1.1", "Package/libc6": "1.1", "Package/openssl": "1.1",
		"Package/nginx": "1.24", "File//etc/hosts": "2", "File//etc/nginx/nginx.conf": "2",
	}, genOpts{attribution: []v1alpha1.Attribution{
		unattended("bash"), unattended("curl"), unattended("libc6"), unattended("openssl"),
		{ID: "Package/nginx", Confidence: v1alpha1.ConfidencePackage, Evidence: []v1alpha1.Evidence{
			{Source: "apt", At: at, User: "alice", Action: "install", Package: "nginx", Program: "apt-get", Command: "hmac-sha256:bbbb"},
		}},
		{ID: "File//etc/nginx/nginx.conf", Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{
			{Source: "sshd", At: at, User: "alice", From: "10.0.0.9"},
			{Source: "sudo", At: at, User: "alice", RunAs: "root", Program: "/usr/bin/vi", Command: "hmac-sha256:cccc"},
		}},
		{ID: "File//etc/hosts", Confidence: v1alpha1.ConfidenceUnknown},
	}})

	got := targetOf(t, h.summary(t, SummaryInput{}), "web-07")
	want := []v1alpha1.ChangeGroup{
		{Kind: "Package", Change: "changed", Count: 4, Objects: []string{"Package/bash", "Package/curl", "Package/libc6", "Package/openssl"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "package", Source: "apt", Program: "/usr/bin/unattended-upgrade", Action: "upgrade"}},
		{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//etc/hosts"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "unknown"}},
		{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//etc/nginx/nginx.conf"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "evidence", Source: "sudo", User: "alice", Program: "/usr/bin/vi"}},
		{Kind: "Package", Change: "added", Count: 1, Objects: []string{"Package/nginx"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "package", Source: "apt", User: "alice", Program: "apt-get", Action: "install"}},
	}
	if diff := cmp.Diff(want, got.Groups); diff != "" {
		t.Errorf("groups (-want +got):\n%s", diff)
	}
	if got.ObjectsChanged != 7 {
		t.Errorf("objects changed = %d, want 7", got.ObjectsChanged)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "hmac-sha256") {
		t.Errorf("the summary holds a sealed command line: %s", b)
	}
}

// Objects whose causes differ only in the log or only in the user are
// two groups, never one.
func TestSummaryGroupsSplitByCause(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web-07", time.Hour)
	web.gen(ago(30*time.Hour), map[string]string{"Package/perl": "1", "Package/tzdata": "1", "File//etc/a": "1", "File//etc/b": "1"}, genOpts{})
	pkg := func(id, source string) v1alpha1.Attribution {
		return v1alpha1.Attribution{ID: id, Confidence: v1alpha1.ConfidencePackage, Evidence: []v1alpha1.Evidence{{Source: source, Action: "upgrade"}}}
	}
	sudo := func(id, user string) v1alpha1.Attribution {
		return v1alpha1.Attribution{ID: id, Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{{Source: "sudo", User: user, Program: "/usr/bin/vi"}}}
	}
	web.gen(ago(time.Hour), map[string]string{"Package/perl": "2", "Package/tzdata": "2", "File//etc/a": "2", "File//etc/b": "2"}, genOpts{
		attribution: []v1alpha1.Attribution{pkg("Package/perl", "dpkg"), pkg("Package/tzdata", "apt"), sudo("File//etc/a", "alice"), sudo("File//etc/b", "bob")},
	})
	got := targetOf(t, h.summary(t, SummaryInput{}), "web-07").Groups
	if len(got) != 4 {
		t.Errorf("groups = %+v, want four: two logs, two users", got)
	}
}

// A large group lists its first objects and counts the others.
func TestSummaryGroupCut(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web-07", time.Hour)
	web.gen(ago(30*time.Hour), map[string]string{"Sysctl/x": "0"}, genOpts{})
	set := map[string]string{}
	for i := range 13 {
		set[fmt.Sprintf("Sysctl/k%02d", i)] = "1"
	}
	web.gen(ago(time.Hour), set, genOpts{})
	g := targetOf(t, h.summary(t, SummaryInput{}), "web-07").Groups
	if len(g) != 1 || g[0].Count != 13 || len(g[0].Objects) != 10 || g[0].More != 3 || g[0].Objects[0] != "Sysctl/k00" {
		t.Errorf("groups = %+v, want one group of 13 listing 10, 3 more", g)
	}
}

// Each reason a target was not seen as expected is named, with when it
// started: an overdue pass, an open blind window, unreachable passes, a
// partial pass and failed kinds. A target with no generation says so.
func TestSummaryNotRead(t *testing.T) {
	h := newSumHarness(t)
	down := sumTargetOf(t, h, "down", time.Hour)
	down.gen(ago(10*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	down.passAt(ago(5*time.Hour), store.PassUnreachable)
	down.passAt(ago(4*time.Hour), store.PassUnreachable)
	part := sumTargetOf(t, h, "part", time.Hour)
	part.gen(ago(30*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	part.passAt(ago(10*time.Minute), store.PassPartial, "Cron")
	never := sumTargetOf(t, h, "never", 24*time.Hour)
	never.passAt(ago(time.Hour), store.PassUnreachable)
	ok := sumTargetOf(t, h, "ok", time.Hour)
	ok.gen(ago(30*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	ok.passAt(ago(10*time.Minute), store.PassUnchanged)

	s := h.summary(t, SummaryInput{})
	d := targetOf(t, s, "down")
	wantDown := []v1alpha1.SummaryNotReadReason{
		{Reason: "overdue", Since: ago(3 * time.Hour)},
		{Reason: "blindWindow", Since: ago(10 * time.Hour)},
		{Reason: "unreachable", Since: ago(5 * time.Hour), Passes: 2},
	}
	if diff := cmp.Diff(wantDown, d.NotRead); diff != "" || d.State != v1alpha1.SummaryNotRead {
		t.Errorf("down: state %s, not read (-want +got):\n%s", d.State, diff)
	}
	if !d.Overdue || d.LastCompletePass == nil || !d.LastCompletePass.Equal(ago(10*time.Hour)) {
		t.Errorf("down: overdue %v, last complete pass %v", d.Overdue, d.LastCompletePass)
	}
	if !cmp.Equal(d.Actions, []string{"lemano history down --passes"}) {
		t.Errorf("down actions = %q", d.Actions)
	}
	p := targetOf(t, s, "part")
	wantPart := []v1alpha1.SummaryNotReadReason{
		{Reason: "partial", Since: ago(10 * time.Minute)},
		{Reason: "kindsFailed", Since: ago(10 * time.Minute), Kinds: []string{"Cron"}},
	}
	if diff := cmp.Diff(wantPart, p.NotRead); diff != "" || p.State != v1alpha1.SummaryNotRead {
		t.Errorf("part: state %s, not read (-want +got):\n%s", p.State, diff)
	}
	n := targetOf(t, s, "never")
	if n.State != v1alpha1.SummaryNotRead || n.To != nil || n.From != nil || n.LastCompletePass != nil || len(n.NotRead) != 1 || n.NotRead[0].Reason != "unreachable" {
		t.Errorf("never = %+v, want not read, unreachable, no generation", n)
	}
	if o := targetOf(t, s, "ok"); o.State != v1alpha1.SummaryUnchanged || len(o.NotRead) != 0 || o.Actions != nil {
		t.Errorf("ok = %+v, want unchanged with nothing to do", o)
	}
	if want := "4 servers since yesterday 09:15: 3 not read, 1 unchanged."; s.Headline != want {
		t.Errorf("headline = %q, want %q", s.Headline, want)
	}
}

// Accepted gaps get a note each, except hostKernel gaps and files that
// hold credentials, which are only counted.
func TestSummaryAcceptedGapNotes(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web", time.Hour)
	web.gen(ago(30*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	hostKernel := "not readable in a user namespace: owned by the host kernel"
	p := store.Pass{ID: "pass-web-gaps", Target: "web", StartedAt: ago(10 * time.Minute), Result: store.PassUnchanged,
		Errors: []store.PassError{
			{Kind: "File", Scope: "/etc/gone", Message: "no longer exists", Reason: "vanished", Accepted: true},
			{Kind: "Sysctl", Scope: "kernel.cad_pid", Message: hostKernel, Reason: "hostKernel", Accepted: true},
			{Kind: "Sysctl", Scope: "vm.mmap_rnd_bits", Message: hostKernel, Reason: "hostKernel", Accepted: true},
			{Kind: "File", Scope: "/etc/ssh/ssh_host_ed25519_key", Message: "not read: a file that holds credentials", Reason: "credentials", Accepted: true},
		}}
	if err := h.store.RecordPass(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	ts := targetOf(t, h.summary(t, SummaryInput{}), "web")
	if !cmp.Equal(ts.Notes, []string{"1 not read, accepted: vanished"}) {
		t.Errorf("notes = %q, want the vanished file alone", ts.Notes)
	}
	want := []v1alpha1.NotReadGap{{Reason: "vanished", Accepted: true, Count: 1}, {Reason: "hostKernel", Accepted: true, Count: 2},
		{Reason: "credentials", Accepted: true, Count: 1}}
	if diff := cmp.Diff(want, ts.GapsNotRead); diff != "" {
		t.Errorf("gapsNotRead (-want +got):\n%s", diff)
	}
}

// An open condition puts a target first, with the command that answers
// it.
func TestSummaryConditions(t *testing.T) {
	h := newSumHarness(t)
	at := ago(time.Hour)
	for _, tc := range []struct {
		cond condition
		want []string
	}{
		{condition{Type: v1alpha1.ConditionHostKeyChanged, Status: "True", LastTransitionTime: at,
			Message: "the host key changed (reinstalled, or the connection is intercepted?); after checking it, pin it with: lemano target rekey a --fingerprint SHA256:abc"},
			[]string{"lemano target rekey a --fingerprint SHA256:abc"}},
		{condition{Type: v1alpha1.ConditionIdentityChanged, Status: "True", LastTransitionTime: at,
			Message: "the machine identity changed (reinstalled or replaced?); confirm with: lemano target confirm-identity b"},
			[]string{"lemano target confirm-identity b"}},
		{condition{Type: v1alpha1.ConditionUnfinishedTrial, Status: "True", LastTransitionTime: at,
			Message: "an unfinished trial was found on the host (t1, in /var/lib/lemano/trial): its timer is gone and nothing undid it at boot, so its files may be the unconfirmed ones; put the files back with: lemano target end-trial c --undo, or keep the current files with: lemano target end-trial c --keep"},
			[]string{"lemano target end-trial c --undo", "lemano target end-trial c --keep"}},
	} {
		name := strings.Fields(tc.want[0])[3]
		tg := sumTargetOf(t, h, name, time.Hour, tc.cond)
		tg.gen(ago(30*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
		tg.passAt(ago(time.Minute), store.PassUnchanged)
	}
	s := h.summary(t, SummaryInput{})
	for name, want := range map[string][]string{
		"a": {"lemano target rekey a --fingerprint SHA256:..."},
		"b": {"lemano target confirm-identity b"},
		"c": {"lemano target end-trial c --undo", "lemano target end-trial c --keep"},
	} {
		got := targetOf(t, s, name)
		if got.State != v1alpha1.SummaryAttention || len(got.Conditions) != 1 {
			t.Errorf("%s: state %s, conditions %+v; want attention", name, got.State, got.Conditions)
		}
		if diff := cmp.Diff(want, got.Actions); diff != "" {
			t.Errorf("%s actions (-want +got):\n%s", name, diff)
		}
	}
	if want := "3 servers since yesterday 09:15: 3 with conditions."; s.Headline != want {
		t.Errorf("headline = %q, want %q", s.Headline, want)
	}
}

// Reverts and trials in the period are listed as such, and the objects a
// revert wrote are attributed to it.
func TestSummaryRevertsAndTrials(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web-07", time.Hour)
	web.gen(ago(30*time.Hour), map[string]string{"File//a": "1", "File//b": "1", "File//c": "1"}, genOpts{})
	web.gen(ago(3*time.Hour), map[string]string{"File//a": "2", "File//b": "2"}, genOpts{attribution: []v1alpha1.Attribution{
		{ID: "File//a", Confidence: v1alpha1.ConfidenceEvidence, Evidence: []v1alpha1.Evidence{{Source: "sudo", User: "alice", Program: "/usr/bin/vi"}}},
		{ID: "File//b", Confidence: v1alpha1.ConfidenceUnknown},
	}})
	src := int64(0)
	web.gen(ago(2*time.Hour), map[string]string{"File//b": "1", "File//c": "0"}, genOpts{
		trigger: store.TriggerRevert, source: &src, approval: v1alpha1.ApprovalTyped,
		changes: []store.Change{{ID: "File//b", Op: "update", Result: store.ChangeApplied}, {ID: "File//c", Op: "update", Result: store.ChangeApplied}},
	})
	web.gen(ago(time.Hour), nil, genOpts{
		trigger: store.TriggerTrial, source: &src,
		trial: &store.Trial{ID: "t1", Window: 600, ExpiresAt: ago(50 * time.Minute), Outcome: store.TrialUndone},
	})

	got := targetOf(t, h.summary(t, SummaryInput{}), "web-07")
	var summaries []string
	for _, g := range got.Generations {
		summaries = append(summaries, fmt.Sprintf("%d %s: %s", g.Seq, g.Trigger, g.Summary))
	}
	wantSummaries := []string{
		"1 discover: no fact changed; objects: 0 added, 0 removed, 2 changed; who changed it: 1 by a user, 1 unknown",
		"2 revert: reverted to 0: 2 applied; approved: yes typed at a terminal",
		"3 trial: trial of the revert to 0 not kept: undone at once",
	}
	if diff := cmp.Diff(wantSummaries, summaries); diff != "" {
		t.Errorf("generations (-want +got):\n%s", diff)
	}
	two := int64(2)
	wantGroups := []v1alpha1.ChangeGroup{
		{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//a"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "evidence", Source: "sudo", User: "alice", Program: "/usr/bin/vi"}},
		{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//c"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "lemano", Source: "revert", Generation: &two}},
	}
	if diff := cmp.Diff(wantGroups, got.Groups); diff != "" {
		t.Errorf("groups (-want +got):\n%s", diff)
	}
}

// Since the baseline, changes are counted from it, with the commands to
// accept them or go back; a target without one says so.
func TestSummarySinceBaseline(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web-07", time.Hour)
	web.gen(ago(300*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	web.gen(ago(200*time.Hour), map[string]string{"Sysctl/b": "1"}, genOpts{})
	web.gen(ago(100*time.Hour), map[string]string{"Sysctl/a": "2"}, genOpts{})
	web.passAt(ago(time.Minute), store.PassUnchanged)
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07", Seq: seqPtr(1)}); err != nil {
		t.Fatal(err)
	}
	db := sumTargetOf(t, h, "db-01", time.Hour)
	db.gen(ago(300*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	db.passAt(ago(time.Minute), store.PassUnchanged)

	s := h.summary(t, SummaryInput{Since: v1alpha1.SinceBaseline})
	if s.Since != nil || !s.Baseline {
		t.Errorf("since %v, baseline %v; want no start and baseline set", s.Since, s.Baseline)
	}
	w := targetOf(t, s, "web-07")
	if w.State != v1alpha1.SummaryChanged || *w.Baseline != 1 || *w.From != 1 || *w.To != 2 || w.ObjectsChanged != 1 {
		t.Errorf("web-07 = %+v, want changed from baseline 1 to 2, one object", w)
	}
	if w.ObjectsChangedSinceBaseline == nil || *w.ObjectsChangedSinceBaseline != 1 {
		t.Errorf("web-07 objects changed since baseline = %v, want 1", w.ObjectsChangedSinceBaseline)
	}
	wantActions := []string{"lemano diff web-07 --baseline", "lemano baseline web-07", "lemano revert web-07 --to 1"}
	if diff := cmp.Diff(wantActions, w.Actions); diff != "" {
		t.Errorf("web-07 actions (-want +got):\n%s", diff)
	}
	d := targetOf(t, s, "db-01")
	if d.State != v1alpha1.SummaryNoBaseline || d.ObjectsChangedSinceBaseline != nil || !cmp.Equal(d.Actions, []string{"lemano baseline db-01"}) {
		t.Errorf("db-01 = %+v, want no baseline and the command to accept one", d)
	}
	if want := "2 servers since their baselines: 1 without a baseline, 1 changed."; s.Headline != want {
		t.Errorf("headline = %q, want %q", s.Headline, want)
	}
}

// A target discovered for the first time in the period is reported as
// such, counted from its generation 0.
func TestSummaryFirstDiscovery(t *testing.T) {
	h := newSumHarness(t)
	web := sumTargetOf(t, h, "web-07", time.Hour)
	web.gen(ago(2*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
	web.gen(ago(time.Hour), map[string]string{"Sysctl/a": "2"}, genOpts{})
	got := targetOf(t, h.summary(t, SummaryInput{}), "web-07")
	if !got.FirstDiscovery || *got.From != 0 || *got.To != 1 || len(got.Generations) != 2 || got.Generations[0].Summary != "first discovery" || got.ObjectsChanged != 1 {
		t.Errorf("web-07 = %+v, want a first discovery counted from 0 to 1", got)
	}
}

func TestSummaryTargetsSelected(t *testing.T) {
	h := newSumHarness(t)
	for _, name := range []string{"web-07", "db-01"} {
		tg := sumTargetOf(t, h, name, time.Hour)
		tg.gen(ago(30*time.Hour), map[string]string{"Sysctl/a": "1"}, genOpts{})
		tg.passAt(ago(time.Minute), store.PassUnchanged)
	}
	all := h.summary(t, SummaryInput{})
	if len(all.Targets) != 2 || all.Targets[0].Name != "db-01" || all.Counts.Unchanged != 2 {
		t.Errorf("all = %+v, want both by name, unchanged", all.Targets)
	}
	named := h.summary(t, SummaryInput{Names: []string{"web-07", "web-07"}})
	if len(named.Targets) != 1 || named.Headline != "1 server since yesterday 09:15: 1 unchanged." {
		t.Errorf("named = %+v, %q", named.Targets, named.Headline)
	}
	sel, err := targets.ParseSelector("role=db")
	if err != nil {
		t.Fatal(err)
	}
	if none := h.summary(t, SummaryInput{Selector: sel}); len(none.Targets) != 0 || none.Headline != "0 servers since yesterday 09:15." {
		t.Errorf("no match = %+v, %q", none.Targets, none.Headline)
	}
	for _, tc := range []struct {
		in   SummaryInput
		want error
	}{
		{SummaryInput{Names: []string{"nope"}}, ErrNotFound},
		{SummaryInput{Since: "yesterday"}, ErrInvalid},
		{SummaryInput{Since: "-1h"}, ErrInvalid},
		{SummaryInput{Names: []string{"web-07"}, Selector: sel}, ErrInvalid},
	} {
		if _, err := h.eng.Summary(t.Context(), tc.in); !errors.Is(err, tc.want) {
			t.Errorf("Summary(%+v): err = %v, want %v", tc.in, err, tc.want)
		}
	}
}

func TestSummaryHeadline(t *testing.T) {
	since := func(d time.Duration) *time.Time { s := summaryNow.Add(-d); return &s }
	for _, tc := range []struct {
		s    v1alpha1.Summary
		want string
	}{
		{v1alpha1.Summary{Since: since(2 * time.Hour), Counts: v1alpha1.SummaryCounts{Targets: 3, Unchanged: 3}},
			"3 servers since 07:15: 3 unchanged."},
		{v1alpha1.Summary{Since: since(24 * time.Hour), Counts: v1alpha1.SummaryCounts{Targets: 14, Attention: 1, NotRead: 1, Changed: 2, Unchanged: 10}},
			"14 servers since yesterday 09:15: 1 with a condition, 1 not read, 2 changed, 10 unchanged."},
		{v1alpha1.Summary{Since: since(168 * time.Hour), Counts: v1alpha1.SummaryCounts{Targets: 1, Changed: 1}},
			"1 server since 2026-10-20 09:15: 1 changed."},
		{v1alpha1.Summary{Baseline: true, Counts: v1alpha1.SummaryCounts{Targets: 1, Unchanged: 1}},
			"1 server since its baseline: 1 unchanged."},
	} {
		if got := headline(&tc.s, summaryNow); got != tc.want {
			t.Errorf("headline = %q, want %q", got, tc.want)
		}
	}
}

// TestSummaryFiftyTargets times a summary of fifty targets. It runs only
// when LEMANO_SUMMARY_TIMING is set, to "OBJECTS,GENERATIONS": the
// objects of each target and the generations each wrote in the day, for
// example 1600,3 (a server of the lab, a few changes a day) or 200,23
// (a change every hour).
func TestSummaryFiftyTargets(t *testing.T) {
	spec := os.Getenv("LEMANO_SUMMARY_TIMING")
	if spec == "" {
		t.Skip("a timing: set LEMANO_SUMMARY_TIMING=OBJECTS,GENERATIONS to run it")
	}
	var objects, gens int
	if _, err := fmt.Sscanf(spec, "%d,%d", &objects, &gens); err != nil || objects < gens || gens < 1 || gens > 23 {
		t.Fatalf("LEMANO_SUMMARY_TIMING=%q: want OBJECTS,GENERATIONS, 1 to 23 generations", spec)
	}
	h := newSumHarness(t)
	for i := range 50 {
		tg := sumTargetOf(t, h, fmt.Sprintf("web-%02d", i), time.Hour)
		set := map[string]string{}
		for k := range objects {
			set[fmt.Sprintf("Sysctl/k%04d", k)] = "0"
		}
		tg.gen(ago(25*time.Hour), set, genOpts{})
		for g := 1; g <= gens; g++ {
			tg.gen(ago(time.Duration(g)*time.Hour), map[string]string{fmt.Sprintf("Sysctl/k%04d", g): strconv.Itoa(g)}, genOpts{})
		}
	}
	start := time.Now()
	s := h.summary(t, SummaryInput{})
	t.Logf("summary of %d targets of %d objects, %d generations each in the period: %v", len(s.Targets), objects, gens, time.Since(start))
	if s.Counts.Changed != 50 || s.Targets[0].ObjectsChanged != gens {
		t.Errorf("counts = %+v, first target %d objects changed; want 50 changed, %d objects", s.Counts, s.Targets[0].ObjectsChanged, gens)
	}
}

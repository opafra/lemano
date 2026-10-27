// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// golden compares got with testdata/name, or rewrites it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil { //nolint:gosec // G306: a golden file in the repository
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path) //nolint:gosec // G304: a golden file of the test
	if err != nil {
		t.Fatalf("%v (run the test with -update to write it)", err)
	}
	if diff := cmp.Diff(string(want), got); diff != "" {
		t.Errorf("%s (-want +got):\n%s", name, diff)
	}
}

func i64(n int64) *int64 { return &n }

// sampleSummary has a target in each state, one with more groups than the
// text shows.
func sampleSummary() *v1alpha1.Summary {
	until := time.Date(2026, 10, 27, 9, 15, 0, 0, time.UTC)
	since := until.Add(-24 * time.Hour)
	at := func(d time.Duration) time.Time { return until.Add(-d) }
	seven := 7
	zero := 0
	last := at(10 * time.Minute)
	web := v1alpha1.TargetSummary{
		Name: "web-07", State: v1alpha1.SummaryChanged, From: i64(12), To: i64(15),
		Generations: []v1alpha1.SummaryGeneration{
			{Seq: 13, Trigger: "discover", CreatedAt: at(8 * time.Hour), Summary: "no fact changed; objects: 1 added, 0 removed, 44 changed"},
			{Seq: 14, Trigger: "discover", CreatedAt: at(3 * time.Hour), Summary: "changed: kernel.running"},
			{Seq: 15, Trigger: "revert", CreatedAt: at(2 * time.Hour), Summary: "reverted to 9: 1 applied; approved: yes typed at a terminal",
				Source: i64(9), Approval: "typed"},
		},
		Facts: []string{"kernel.running"},
		Groups: []v1alpha1.ChangeGroup{
			{Kind: "Package", Change: "changed", Count: 41, More: 31,
				Objects:     []string{"Package/bash", "Package/curl", "Package/libc6", "Package/libssl3", "Package/openssl", "Package/perl", "Package/python3", "Package/sudo", "Package/tzdata", "Package/vim"},
				Attribution: v1alpha1.GroupAttribution{Confidence: "package", Source: "apt", Program: "/usr/bin/unattended-upgrade", Action: "upgrade"}},
			{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//etc/hosts"},
				Attribution: v1alpha1.GroupAttribution{Confidence: "unknown"}},
			{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//etc/nginx/nginx.conf"},
				Attribution: v1alpha1.GroupAttribution{Confidence: "evidence", Source: "sudo", User: "alice", Program: "/usr/bin/vi"}},
			{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//etc/sysctl.d/99-lemano.conf"},
				Attribution: v1alpha1.GroupAttribution{Confidence: "lemano", Source: "revert", Generation: i64(15)}},
			{Kind: "Package", Change: "added", Count: 1, Objects: []string{"Package/nginx"},
				Attribution: v1alpha1.GroupAttribution{Confidence: "package", Source: "apt", User: "alice", Program: "apt-get", Action: "install"}},
		},
		ObjectsChanged: 45, ObjectsChangedSinceBaseline: &seven, LastCompletePass: &last,
		Actions: []string{"lemano diff web-07 12 15"},
	}
	// Ten more groups of one: the text shows what fits in about ten
	// lines and points to the diff.
	for i := range 10 {
		web.Groups = append(web.Groups, v1alpha1.ChangeGroup{Kind: "Sysctl", Change: "changed", Count: 1,
			Objects: []string{fmt.Sprintf("Sysctl/net.core.k%d", i)}, Attribution: v1alpha1.GroupAttribution{Confidence: "unknown"}})
	}
	web.ObjectsChanged += 10
	return &v1alpha1.Summary{
		FormatVersion: "1.0", Since: &since, Until: until,
		Headline: "4 servers since yesterday 09:15: 1 with a condition, 1 not read, 1 changed, 1 unchanged.",
		Counts:   v1alpha1.SummaryCounts{Targets: 4, Attention: 1, NotRead: 1, Changed: 1, Unchanged: 1},
		Targets: []v1alpha1.TargetSummary{
			{Name: "app-01", State: v1alpha1.SummaryUnchanged, From: i64(3), To: i64(3), LastCompletePass: &last, ObjectsChangedSinceBaseline: &zero},
			{Name: "db-01", State: v1alpha1.SummaryAttention, From: i64(4), To: i64(4), LastCompletePass: &last, KindsNotRead: 1,
				Conditions: []v1alpha1.Condition{{Type: "HostKeyChanged", Status: "True", Reason: "HostKeyChanged", LastTransitionTime: at(2 * time.Hour),
					Message: "the host key changed (reinstalled, or the connection is intercepted?); after checking it, pin it with: lemano target rekey db-01 --fingerprint SHA256:Yk2b"}},
				Actions: []string{"lemano target rekey db-01 --fingerprint SHA256:..."}},
			{Name: "mail-02", State: v1alpha1.SummaryNotRead, From: i64(8), To: i64(8), Overdue: true,
				LastCompletePass: ptrTime(at(6 * time.Hour)),
				NotRead: []v1alpha1.SummaryNotReadReason{
					{Reason: "overdue", Since: at(3 * time.Hour)},
					{Reason: "blindWindow", Since: at(6 * time.Hour)},
					{Reason: "unreachable", Since: at(5 * time.Hour), Passes: 4},
				},
				Actions: []string{"lemano history mail-02 --passes"}},
			web,
		},
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

// headlineOnly needs nobody.
func headlineOnly() *v1alpha1.Summary {
	s := sampleSummary()
	s.Targets = s.Targets[:1]
	s.Counts = v1alpha1.SummaryCounts{Targets: 1, Unchanged: 1}
	s.Headline = "1 server since yesterday 09:15: 1 unchanged."
	return s
}

func TestSummaryOutputs(t *testing.T) {
	for _, tc := range []struct {
		name    string
		summary *v1alpha1.Summary
		args    []string
	}{
		{"text.golden", sampleSummary(), nil},
		{"text-headline-only.golden", headlineOnly(), nil},
		{"json.golden", sampleSummary(), []string{"-o", "json"}},
		{"yaml.golden", sampleSummary(), []string{"-o", "yaml"}},
		{"prometheus.golden", sampleSummary(), []string{"-o", "prometheus"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fc := &fakeClient{t: t, summary: func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) { return tc.summary, nil }}
			code, stdout, stderr := run(t, fc, append([]string{"summary"}, tc.args...)...)
			if code != ExitOK || stderr != "" {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			golden(t, filepath.Join("summary", tc.name), stdout)
		})
	}
}

// The text never shows an unchanged target, and with nothing to show it
// is the headline alone.
func TestSummaryTextHidesUnchanged(t *testing.T) {
	fc := &fakeClient{t: t, summary: func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) { return sampleSummary(), nil }}
	_, stdout, _ := run(t, fc, "summary")
	if strings.Contains(stdout, "app-01") {
		t.Errorf("the text names the unchanged target:\n%s", stdout)
	}
	fc.summary = func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) { return headlineOnly(), nil }
	if _, stdout, _ := run(t, fc, "summary"); strings.Count(stdout, "\n") != 1 {
		t.Errorf("with nothing to show, the text is %q, want the headline alone", stdout)
	}
}

func TestSummaryRequest(t *testing.T) {
	var got v1alpha1.SummaryRequest
	fc := &fakeClient{t: t, summary: func(r v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) {
		got = r
		return headlineOnly(), nil
	}}
	run(t, fc, "summary", "web-07", "db-01", "--since", "168h")
	if diff := cmp.Diff(v1alpha1.SummaryRequest{Names: []string{"web-07", "db-01"}, Since: "168h"}, got); diff != "" {
		t.Errorf("request (-want +got):\n%s", diff)
	}
	run(t, fc, "summary", "-l", "env=prod", "--since", "baseline")
	if diff := cmp.Diff(v1alpha1.SummaryRequest{Selector: "env=prod", Since: "baseline"}, got); diff != "" {
		t.Errorf("request (-want +got):\n%s", diff)
	}
	run(t, fc, "summary")
	if got.Since != "24h" {
		t.Errorf("default period = %q, want 24h", got.Since)
	}
}

func TestSummaryUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"summary", "-o", "xml"},
		{"summary", "--since", "yesterday"},
		{"summary", "--since", "-2h"},
		{"summary", "web-07", "-l", "role=web"},
	} {
		code, _, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage {
			t.Errorf("%q: exit %d, want %d; stderr %s", args, code, ExitUsage, stderr)
		}
	}
}

func TestSummaryDetailedExitCode(t *testing.T) {
	for _, tc := range []struct {
		summary *v1alpha1.Summary
		flag    bool
		want    int
	}{
		{sampleSummary(), true, ExitChanged},
		{headlineOnly(), true, ExitOK},
		{sampleSummary(), false, ExitOK},
	} {
		fc := &fakeClient{t: t, summary: func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) { return tc.summary, nil }}
		args := []string{"summary", "-o", "json"}
		if tc.flag {
			args = append(args, "--detailed-exitcode")
		}
		if code, _, stderr := run(t, fc, args...); code != tc.want || stderr != "" {
			t.Errorf("%q with %q: exit %d (stderr %q), want %d", args, tc.summary.Headline, code, stderr, tc.want)
		}
	}
	// A failure keeps its own code.
	fc := &fakeClient{t: t, summary: func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonIntegrity, Message: "broken"}
	}}
	if code, _, _ := run(t, fc, "summary", "--detailed-exitcode"); code != ExitIntegrity {
		t.Errorf("failure: exit %d, want %d", code, ExitIntegrity)
	}
}

// --out writes the whole output to the file, replacing it by a rename,
// and leaves no temporary file; standard output stays empty.
func TestSummaryOut(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "lemano.prom")
	fc := &fakeClient{t: t, summary: func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) { return sampleSummary(), nil }}
	code, stdout, stderr := run(t, fc, "summary", "-o", "prometheus", "--out", out)
	if code != ExitOK || stdout != "" || stderr != "" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	_, want, _ := run(t, fc, "summary", "-o", "prometheus")
	got, err := os.ReadFile(out) //nolint:gosec // G304: a test reads the files it wrote
	if err != nil || string(got) != want {
		t.Fatalf("file = %q, %v; want the output", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Errorf("folder holds %v, want the file alone", entries)
	}
}

// The file is replaced by a rename: a reader that opened the old file
// keeps reading it whole, and the new one appears whole.
func TestWriteFileAtomicRenames(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "summary.txt")
	if err := writeFileAtomic(name, []byte("old\n")); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	r, err := os.Open(name) //nolint:gosec // G304: a test reads the files it wrote
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if err := writeFileAtomic(name, []byte("new and longer\n")); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if os.SameFile(before, after) {
		t.Error("the file was written in place, not replaced by a rename")
	}
	buf := make([]byte, 64)
	n, _ := r.Read(buf)
	if string(buf[:n]) != "old\n" {
		t.Errorf("the reader of the old file read %q, want it whole", buf[:n])
	}
	if b, _ := os.ReadFile(name); string(b) != "new and longer\n" { //nolint:gosec // G304: a test reads the files it wrote
		t.Errorf("file = %q", b)
	}
	if err := writeFileAtomic(dir+string(filepath.Separator), []byte("x")); err == nil {
		t.Error("a folder was accepted as --out")
	}
}

func TestPrometheusEscaping(t *testing.T) {
	s := &v1alpha1.Summary{Targets: []v1alpha1.TargetSummary{{
		Name:       "odd\"name\\with\nbreak",
		Conditions: []v1alpha1.Condition{{Type: "Odd\"Type"}},
	}}}
	var b strings.Builder
	printPrometheus(&b, s)
	for _, want := range []string{
		`lemano_pass_overdue{target="odd\"name\\with\nbreak"} 0`,
		`lemano_condition{target="odd\"name\\with\nbreak",condition="Odd\"Type"} 1`,
	} {
		if !strings.Contains(b.String(), want+"\n") {
			t.Errorf("output lacks %s:\n%s", want, b.String())
		}
	}
	if got := escapeHelp("a\\b\nc"); got != `a\\b\nc` {
		t.Errorf("escapeHelp = %q", got)
	}
}

func TestNotReadTextUnderAMinute(t *testing.T) {
	now := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		r    v1alpha1.SummaryNotReadReason
		want string
	}{
		{v1alpha1.SummaryNotReadReason{Reason: v1alpha1.NotReadUnreachable, Since: now, Passes: 1},
			"unreachable for under a minute (1 pass)"},
		{v1alpha1.SummaryNotReadReason{Reason: v1alpha1.NotReadUnreachable, Since: now.Add(-30 * time.Second), Passes: 2},
			"unreachable for under a minute (2 passes)"},
		{v1alpha1.SummaryNotReadReason{Reason: v1alpha1.NotReadUnreachable, Since: now.Add(-5 * time.Hour), Passes: 4},
			"unreachable for 5h (4 passes)"},
	} {
		if got := notReadText(tc.r, now); got != tc.want {
			t.Errorf("notReadText = %q, want %q", got, tc.want)
		}
	}
}

func TestGroupText(t *testing.T) {
	for _, tc := range []struct {
		g    v1alpha1.ChangeGroup
		want string
	}{
		{v1alpha1.ChangeGroup{Kind: "Package", Change: "changed", Count: 41, Objects: []string{"Package/a", "Package/b", "Package/c", "Package/d"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "package", Source: "apt", Program: "/usr/bin/unattended-upgrade", Action: "upgrade"}},
			"41 packages upgraded by apt (unattended-upgrade): a, b, c and 38 more"},
		{v1alpha1.ChangeGroup{Kind: "Package", Change: "added", Count: 1, Objects: []string{"Package/nginx"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "package", Source: "dnf", User: "alice", Action: "install"}},
			"Package nginx installed by alice (dnf)"},
		{v1alpha1.ChangeGroup{Kind: "Package", Change: "removed", Count: 2, Objects: []string{"Package/a", "Package/b"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "package", Source: "dpkg", Action: "remove"}},
			"2 packages removed by dpkg: a, b"},
		{v1alpha1.ChangeGroup{Kind: "File", Change: "changed", Count: 3, Objects: []string{"File//etc/a", "File//etc/b", "File//etc/c"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "package", Source: "apt", Program: "apt", User: "alice", Action: "upgrade"}},
			"3 files changed by alice (apt): /etc/a, /etc/b, /etc/c"},
		{v1alpha1.ChangeGroup{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//etc/nginx/nginx.conf"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "evidence", Source: "sudo", User: "alice"}},
			"File /etc/nginx/nginx.conf changed by alice (sudo)"},
		{v1alpha1.ChangeGroup{Kind: "Cron", Change: "added", Count: 1, Objects: []string{"Cron/x"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "evidence", Source: "auditd"}},
			"Cron x added by an unknown user (auditd)"},
		{v1alpha1.ChangeGroup{Kind: "File", Change: "changed", Count: 1, Objects: []string{"File//etc/hosts"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "unknown"}},
			"File /etc/hosts changed (unknown)"},
		{v1alpha1.ChangeGroup{Kind: "Sysctl", Change: "changed", Count: 2, Objects: []string{"Sysctl/a", "Sysctl/b"},
			Attribution: v1alpha1.GroupAttribution{Confidence: "lemano", Source: "trial", Generation: i64(9)}},
			"2 kernel parameters changed by a trial (generation 9): a, b"},
	} {
		if got := groupText(tc.g); got != tc.want {
			t.Errorf("groupText = %q, want %q", got, tc.want)
		}
	}
}

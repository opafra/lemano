// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/testutil"
	builtin "github.com/opafra/lemano/kinds"
)

// cronKinds is Sysctl with the built-in Cron kind.
func cronKinds(t *testing.T) *kinds.Set {
	t.Helper()
	m := fstest.MapFS{}
	for _, f := range []string{"kind.yaml", "schema.json", "read.sh"} {
		b, err := fs.ReadFile(builtin.FS, "cron/"+f)
		if err != nil {
			t.Fatal(err)
		}
		m["cron/"+f] = &fstest.MapFile{Data: b}
	}
	return loadTestKinds(t, m)
}

// cronEntry is a crontab line as the Cron step sends it: named by its
// scope and the SHA-256 of its schedule, user and command.
func cronEntry(file, schedule, command string) testutil.Object {
	sum := sha256.Sum256([]byte(schedule + "\troot\t" + command))
	source := "cron.d"
	if file == "/etc/crontab" {
		source = "crontab"
	}
	return testutil.Object{Kind: "Cron", ID: file + "/" + hex.EncodeToString(sum[:]), Fields: [][2]string{
		{"source", source}, {"user", "root"}, {"file", file}, {"schedule", schedule}, {"command", command},
	}}
}

var (
	entryA   = cronEntry("/etc/crontab", "17 * * * *", "run-parts /etc/cron.hourly")
	entryB   = cronEntry("/etc/crontab", "25 6 * * *", "run-parts /etc/cron.daily")
	entryC   = cronEntry("/etc/cron.d/backup", "0 3 * * *", "/usr/local/bin/backup")
	periodic = testutil.Object{Kind: "Cron", ID: "/etc/cron.daily/logrotate", Fields: [][2]string{
		{"source", "periodic"}, {"user", "root"}, {"file", "/etc/cron.daily/logrotate"}, {"period", "daily"}, {"command", "/etc/cron.daily/logrotate"},
	}}
)

// cronStream is a pass run as the login user with these Cron objects and
// a permission-denied gap for each path in denied.
func cronStream(objs []testutil.Object, denied ...string) fake.Response {
	var errs []testutil.KindError
	for _, d := range denied {
		errs = append(errs, testutil.KindError{Kind: "Cron", Scope: d, Message: "permission denied"})
	}
	return fake.Response{
		Stdout:    testutil.Stream{Facts: testutil.DebianFacts("web-07"), Objects: objs, KindErrors: errs}.Bytes(),
		Privilege: connector.PrivilegeUser,
	}
}

// keys of the Cron objects of a generation, sorted.
func cronKeys(g store.Generation) []string {
	var out []string
	for k := range g.Objects {
		if strings.HasPrefix(k, "Cron/") {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// TestSourceNotReadKeepsItsObjects is acceptance item 3 of L1.2 on the
// engine: when a kind that was read cannot read one of its files (the
// system crontab) or directories (/etc/cron.d), the objects read from
// them before are kept unchanged, marked not read with the pass that
// could not read them, instead of being recorded as removed; the pass is
// still complete on a target run without root on purpose.
func TestSourceNotReadKeepsItsObjects(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = cronKinds(t)
	all := []testutil.Object{entryA, entryB, entryC, periodic}
	h.host("web-07",
		cronStream(all),
		cronStream([]testutil.Object{periodic}, "/etc/crontab", "/etc/cron.d"),
		cronStream([]testutil.Object{periodic}, "/etc/crontab", "/etc/cron.d"),
		cronStream([]testutil.Object{entryA, entryC, periodic}),
	)
	tg := userTarget("web-07")

	h.discoverFull(t, tg)
	g0, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	keys := cronKeys(g0)
	if len(keys) != 4 {
		t.Fatalf("generation 0 Cron objects = %v, want 4", keys)
	}
	// The entries are named by a keyed hash: find each by its record.
	keyOf := func(o testutil.Object) string {
		for _, k := range keys {
			st := h.cronStatus(t, g0, k)
			if k != "Cron/"+periodic.ID && st["file"] == o.Fields[2][1] && st["schedule"] == o.Fields[3][1] {
				return k
			}
		}
		t.Fatalf("no key for %s", o.ID)
		return ""
	}
	a, b, c := keyOf(entryA), keyOf(entryB), keyOf(entryC)

	second := h.discoverFull(t, tg)
	if second.Result != v1alpha1.PassChanged || second.Generation == nil || *second.Generation != 1 {
		t.Fatalf("second pass = %+v, want a complete pass that writes generation 1", second)
	}
	if !allExpected(second.Errors) {
		t.Errorf("second pass errors = %+v, want only expected gaps", second.Errors)
	}
	g1, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(g0.Objects, g1.Objects); diff != "" {
		t.Errorf("generation 1 objects differ from generation 0's (-0 +1):\n%s", diff)
	}
	wantNotRead := []store.NotRead{
		{Kind: "Cron", Source: "/etc/cron.d", PassID: second.PassID, Objects: []string{c}},
		{Kind: "Cron", Source: "/etc/crontab", PassID: second.PassID, Objects: sorted(a, b)},
	}
	if diff := cmp.Diff(wantNotRead, g1.Observation.NotRead); diff != "" {
		t.Errorf("generation 1 notRead (-want +got):\n%s", diff)
	}
	if second.Coverage == nil || second.Coverage.Objects["Cron"] != 4 || len(second.Coverage.SourcesNotRead) != 2 {
		t.Errorf("second pass coverage = %+v, want 4 Cron objects and 2 sources not read", second.Coverage)
	}

	// Diff and get say so.
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Objects.Added)+len(d.Objects.Removed)+len(d.Objects.Changed) != 0 || len(d.NotRead) != 2 || d.NotRead[1].Source != "/etc/crontab" {
		t.Errorf("diff 0 1 = objects %+v, notRead %+v; want no object change and two sources not read", d.Objects, d.NotRead)
	}
	got, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if cov := got.Status.Coverage; cov == nil || len(cov.SourcesNotRead) != 2 || cov.SourcesNotRead[0].PassID != second.PassID {
		t.Errorf("get target coverage = %+v, want the two sources not read since the second pass", cov)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if s := hist.Generations[1].Summary; !strings.Contains(s, "not read: Cron /etc/cron.d (1 object kept), Cron /etc/crontab (2 objects kept)") {
		t.Errorf("history summary = %q", s)
	}

	// Still not readable: nothing new to record, the first pass that
	// could not read them stays named.
	third := h.discoverFull(t, tg)
	if third.Result != v1alpha1.PassUnchanged || third.Generation != nil {
		t.Errorf("third pass = %+v, want unchanged", third)
	}
	if third.Coverage == nil || len(third.Coverage.SourcesNotRead) != 2 || third.Coverage.SourcesNotRead[0].PassID != second.PassID {
		t.Errorf("third pass coverage = %+v, want the sources not read since the second pass", third.Coverage)
	}

	// Readable again, with one entry really gone: it is removed now.
	fourth := h.discoverFull(t, tg)
	if fourth.Generation == nil || *fourth.Generation != 2 {
		t.Fatalf("fourth pass = %+v, want generation 2", fourth)
	}
	want := v1alpha1.ObjectDiff{Added: []string{}, Removed: []string{b}, Changed: []string{}}
	if fourth.Objects == nil || !cmp.Equal(*fourth.Objects, want) {
		t.Errorf("fourth pass objects = %+v, want %s removed", fourth.Objects, b)
	}
	g2, err := h.store.Generation(t.Context(), "web-07", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(g2.Observation.NotRead) != 0 {
		t.Errorf("generation 2 notRead = %+v, want none", g2.Observation.NotRead)
	}
}

// TestSourceNotReadWholeKindSkipped: a kind that could read nothing at
// all is skipped as a whole, as before, and keeps no objects.
func TestSourceNotReadWholeKindSkipped(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = cronKinds(t)
	h.host("web-07",
		cronStream([]testutil.Object{entryA, periodic}),
		cronStream(nil, "/etc/crontab", "/etc/cron.daily"),
	)
	tg := userTarget("web-07")
	h.discoverFull(t, tg)
	r := h.discoverFull(t, tg)
	if r.Generation == nil || r.Coverage == nil || !slices.Contains(r.Coverage.KindsSkipped, "Cron") {
		t.Fatalf("second pass = %+v, want Cron skipped and a generation", r)
	}
	g1, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	if keys := cronKeys(g1); len(keys) != 0 || len(g1.Observation.NotRead) != 0 {
		t.Errorf("generation 1: Cron objects %v, notRead %+v; want none", keys, g1.Observation.NotRead)
	}
}

// TestSourceNotReadOnRootTarget: on a target that expects root, the same
// gap keeps the objects too, and makes the pass partial.
func TestSourceNotReadOnRootTarget(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = cronKinds(t)
	h.host("web-07",
		cronStream([]testutil.Object{entryA, periodic}),
		cronStream([]testutil.Object{periodic}, "/etc/crontab"),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	r := h.discoverFull(t, tg)
	if r.Result != v1alpha1.PassPartial || r.Generation == nil {
		t.Fatalf("second pass = %+v, want partial with a generation", r)
	}
	g0, _ := h.store.Generation(t.Context(), "web-07", 0)
	g1, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !cmp.Equal(cronKeys(g0), cronKeys(g1)) || len(g1.Observation.NotRead) != 1 || g1.Status != store.StatusPartial {
		t.Errorf("generation 1: Cron %v (want %v), notRead %+v, status %s", cronKeys(g1), cronKeys(g0), g1.Observation.NotRead, g1.Status)
	}
}

// unreadableCrontab is the system crontab as a pass run without root sees
// it after it was made readable by root only: listed, with its metadata,
// and with a permission gap in place of its hash.
func unreadableCrontab(mode string, size int) fake.Response {
	file := testutil.Object{Kind: "File", ID: "/etc/crontab", Fields: [][2]string{
		{"type", "file"}, {"owner", "root"}, {"group", "root"}, {"mode", mode},
		{"mtime", "1700000000"}, {"atime", "1700000001"}, {"size", strconv.Itoa(size)},
		{"ownership", "none"},
	}}
	return fake.Response{Privilege: connector.PrivilegeUser, Stdout: testutil.Stream{
		Facts: testutil.DebianFacts("web-07"), Objects: []testutil.Object{file},
		KindErrors: []testutil.KindError{{Kind: "File", Scope: "/etc/crontab", Message: "permission denied"}},
	}.Bytes()}
}

// asUser makes a recorded response that of a script run as the login user.
func asUser(r fake.Response) fake.Response {
	r.Privilege = connector.PrivilegeUser
	return r
}

// TestFileListedNotReadKeepsItsContent: a file that can be listed but not
// read (the system crontab made readable by root only, on a target run
// without root) keeps the fields of its earlier record that describe its
// content, marked not read, so that its diff shows no content removed,
// and a later pass that can read the file again clears the mark.
func TestFileListedNotReadKeepsItsContent(t *testing.T) {
	h := newBuiltinHarness(t)
	crontab := []byte("17 * * * * root run-parts /etc/cron.hourly\n")
	h.host("web-07",
		asUser(inventory(builtinFile("/etc/crontab", crontab))),
		asUser(contentResponse(testutil.Content{Path: "/etc/crontab", Data: crontab})),
		unreadableCrontab("0644", len(crontab)),
		unreadableCrontab("0644", len(crontab)),
		asUser(inventory(builtinFile("/etc/crontab", crontab))),
	)
	tg := userTarget("web-07")
	h.discoverFull(t, tg)

	second := h.discoverFull(t, tg)
	if second.Generation == nil || *second.Generation != 1 {
		t.Fatalf("second pass = %+v, want generation 1: the file is now marked not read", second)
	}
	before := h.record(t, 0, "File//etc/crontab")["status"].(map[string]any)
	after := h.record(t, 1, "File//etc/crontab")["status"].(map[string]any)
	for _, f := range []string{"sha256Mac", "contentHash", "content"} {
		if before[f] == nil || !cmp.Equal(before[f], after[f]) {
			t.Errorf("%s = %v after, %v before: want it kept", f, after[f], before[f])
		}
	}
	g1, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	wantNotRead := []store.NotRead{{Kind: "File", Source: "/etc/crontab", PassID: second.PassID, Kept: store.KeptContent, Objects: []string{"File//etc/crontab"}}}
	if diff := cmp.Diff(wantNotRead, g1.Observation.NotRead); diff != "" {
		t.Errorf("generation 1 notRead (-want +got):\n%s", diff)
	}

	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Objects.Changed) != 0 || len(d.Objects.Fields) != 0 {
		t.Errorf("diff objects = %+v, want no change: the content fields are kept", d.Objects)
	}
	if len(d.NotRead) != 1 || d.NotRead[0].Kept != v1alpha1.KeptContent || d.NotRead[0].Source != "/etc/crontab" {
		t.Errorf("diff notRead = %+v, want the crontab, content kept", d.NotRead)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if s := hist.Generations[1].Summary; !strings.Contains(s, "not read: File /etc/crontab (content kept)") {
		t.Errorf("history summary = %q", s)
	}

	// Still unreadable: nothing new, the first pass that could not read
	// it stays named.
	third := h.discoverFull(t, tg)
	if third.Result != v1alpha1.PassUnchanged || third.Generation != nil {
		t.Errorf("third pass = %+v, want unchanged", third)
	}
	if third.Coverage == nil || len(third.Coverage.SourcesNotRead) != 1 || third.Coverage.SourcesNotRead[0].PassID != second.PassID {
		t.Errorf("third pass coverage = %+v, want the crontab not read since the second pass", third.Coverage)
	}

	// Readable again with the same content: the mark goes, and the record
	// is the same, so no generation is written for the mark's sake alone
	// beyond the one that records that it went.
	fourth := h.discoverFull(t, tg)
	if fourth.Generation == nil || *fourth.Generation != 2 {
		t.Fatalf("fourth pass = %+v, want generation 2", fourth)
	}
	g2, err := h.store.Generation(t.Context(), "web-07", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(g2.Observation.NotRead) != 0 {
		t.Errorf("generation 2 notRead = %+v, want none", g2.Observation.NotRead)
	}
	if fourth.Objects == nil || len(fourth.Objects.Changed) != 0 {
		t.Errorf("fourth pass objects = %+v, want no object changed", fourth.Objects)
	}
}

func sorted(s ...string) []string {
	slices.Sort(s)
	return s
}

// cronStatus reads the status of a stored record.
func (h *harness) cronStatus(t *testing.T, g store.Generation, key string) map[string]any {
	t.Helper()
	rec, err := h.eng.readRecord(t.Context(), key, g.Objects[key])
	if err != nil {
		t.Fatal(err)
	}
	return rec["status"].(map[string]any)
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
	builtin "github.com/opafra/lemano/kinds"
)

// testFileKind is a small File kind for the engine's tests; the real one
// comes with its own read step.
const testFileKind = `format: 1
kind: File
version: 0.1.0
family: linux
description: A file, for tests
identity: [path]
fields:
  volatile: [mtime]
adapters:
  any:
    needs: [find]
safety: { heal: true, delete: false, needsVM: false }
`

const testFileSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "properties": {
    "status": {
      "type": "object",
      "additionalProperties": false,
      "required": ["type"],
      "properties": {
        "type": { "enum": ["file", "dir", "symlink"] },
        "size": { "type": "integer", "minimum": 0 },
        "sha256": { "type": "string" },
        "owner": { "type": "string" },
        "mtime": { "type": "string" }
      }
    }
  }
}`

// testKinds is the built-in Sysctl kind and the test File kind.
func testKinds(t *testing.T) *kinds.Set {
	t.Helper()
	return loadTestKinds(t, fstest.MapFS{
		"file/kind.yaml":   {Data: []byte(testFileKind)},
		"file/schema.json": {Data: []byte(testFileSchema)},
		"file/read.sh":     {Data: []byte(":\n")},
	})
}

// sysctlKinds is the built-in Sysctl kind alone. The harness feeds the
// engine recorded streams that speak of Sysctl and the test File kind
// only, so the other built-in kinds stay out of these tests.
func sysctlKinds(t *testing.T) *kinds.Set {
	t.Helper()
	return loadTestKinds(t, fstest.MapFS{})
}

func loadTestKinds(t *testing.T, m fstest.MapFS) *kinds.Set {
	t.Helper()
	for _, name := range []string{"helpers.sh", "sysctl/kind.yaml", "sysctl/schema.json", "sysctl/read.sh"} {
		b, err := fs.ReadFile(builtin.FS, name)
		if err != nil {
			t.Fatal(err)
		}
		m[name] = &fstest.MapFile{Data: b}
	}
	set, err := kinds.Load(m)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func sysctl(key, live string) testutil.Object {
	return testutil.Object{Kind: "Sysctl", ID: key, Fields: [][2]string{{"live", live}}}
}

func fileObj(path string, content []byte, mtime string) testutil.Object {
	sum := sha256.Sum256(content)
	return testutil.Object{Kind: "File", ID: path, Fields: [][2]string{
		{"type", "file"}, {"size", strconv.Itoa(len(content))},
		{"sha256", hex.EncodeToString(sum[:])}, {"owner", "root"}, {"mtime", mtime},
	}}
}

func inventory(objs ...testutil.Object) fake.Response {
	return fake.Response{Stdout: testutil.Stream{Facts: testutil.DebianFacts("web-07"), Objects: objs}.Bytes()}
}

func contentResponse(files ...testutil.Content) fake.Response {
	return fake.Response{Stdout: testutil.Stream{Contents: files}.Bytes()}
}

func (h *harness) discoverFull(t *testing.T, tg targets.Target) v1alpha1.DiscoverResult {
	t.Helper()
	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: []targets.Target{tg}})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	return resp.Results[0]
}

func (h *harness) record(t *testing.T, seq int64, key string) map[string]any {
	t.Helper()
	g, err := h.store.Generation(t.Context(), "web-07", seq)
	if err != nil {
		t.Fatal(err)
	}
	hash, ok := g.Objects[key]
	if !ok {
		t.Fatalf("generation %d has no object %s; it has %v", seq, key, keys(g.Objects))
	}
	doc, err := h.store.Object(t.Context(), hash)
	if err != nil {
		t.Fatal(err)
	}
	var rec map[string]any
	if err := json.Unmarshal(doc, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestSysctlObjectsAndCountedChange(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = sysctlKinds(t)
	h.host("web-07",
		inventory(sysctl("net.ipv4.ip_forward", "0"), sysctl("vm.swappiness", "60")),
		inventory(sysctl("vm.swappiness", "60"), sysctl("net.ipv4.ip_forward", "0")),
		inventory(sysctl("net.ipv4.ip_forward", "1"), sysctl("vm.swappiness", "60")),
	)
	tg := target("web-07", nil)

	first := h.discoverFull(t, tg)
	if first.Generation == nil || *first.Generation != 0 || first.Result != v1alpha1.PassChanged {
		t.Fatalf("first pass = %+v, want generation 0", first)
	}
	if first.Coverage == nil || !slices.Contains(first.Coverage.KindsRead, "Sysctl") || first.Coverage.Objects["Sysctl"] != 2 {
		t.Errorf("coverage = %+v, want Sysctl read with 2 objects", first.Coverage)
	}
	rec := h.record(t, 0, "Sysctl/net.ipv4.ip_forward")
	want := map[string]any{"kind": "Sysctl", "id": "net.ipv4.ip_forward", "kindVersion": "1.0.0", "status": map[string]any{"live": "0"}}
	if diff := cmp.Diff(want, rec); diff != "" {
		t.Errorf("object record (-want +got):\n%s", diff)
	}

	// The same objects in another order: nothing counted changed.
	second := h.discoverFull(t, tg)
	if second.Result != v1alpha1.PassUnchanged || second.Generation != nil {
		t.Errorf("second pass = %+v, want unchanged", second)
	}

	third := h.discoverFull(t, tg)
	if third.Generation == nil || *third.Generation != 1 {
		t.Fatalf("third pass = %+v, want generation 1", third)
	}
	wantDiff := v1alpha1.ObjectDiff{Added: []string{}, Removed: []string{}, Changed: []string{"Sysctl/net.ipv4.ip_forward"}}
	if third.Objects == nil || !cmp.Equal(*third.Objects, wantDiff) || len(third.Changed) != 0 {
		t.Errorf("third pass objects = %+v, facts = %v; want only the sysctl changed", third.Objects, third.Changed)
	}
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// diff also names the field that changed.
	wantDiff.Fields = map[string][]v1alpha1.FieldChange{"Sysctl/net.ipv4.ip_forward": {
		{Path: "/status/live", Op: v1alpha1.FieldReplace, From: json.RawMessage(`"0"`), To: json.RawMessage(`"1"`)},
	}}
	if diff := cmp.Diff(wantDiff, d.Objects); diff != "" || len(d.Facts) != 0 {
		t.Errorf("diff 0 1: objects (-want +got):\n%s\nfacts: %v", diff, d.Facts)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if s := hist.Generations[1].Summary; !strings.Contains(s, "objects: 0 added, 0 removed, 1 changed") {
		t.Errorf("history summary = %q", s)
	}
	v, err := h.eng.Verify(t.Context(), "web-07")
	if err != nil || !v.OK || v.Objects != 3 {
		t.Errorf("verify = %+v, %v; want ok with 3 objects", v, err)
	}
	st, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Status.Coverage; c == nil || c.Objects["Sysctl"] != 2 || !slices.Contains(c.KindsRead, "Sysctl") {
		t.Errorf("get target coverage = %+v", c)
	}
}

func TestFailedKindKeepsItsObjects(t *testing.T) {
	h := newHarness(t)
	stopped := fake.Response{Stdout: testutil.Stream{
		Facts:      testutil.SetFact(testutil.DebianFacts("web-07"), "hostname", "renamed"),
		Objects:    []testutil.Object{sysctl("vm.swappiness", "10")},
		KindErrors: []testutil.KindError{{Kind: "Sysctl", Scope: "", Message: "stopped after 60s, the time limit per step"}},
	}.Bytes()}
	missing := fake.Response{Stdout: testutil.Stream{
		Facts:      testutil.DebianFacts("web-07"),
		KindErrors: []testutil.KindError{{Kind: "Sysctl", Scope: "sysctl", Message: "sysctl: command not found"}},
	}.Bytes()}
	h.host("web-07", inventory(sysctl("vm.swappiness", "60")), stopped, missing)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)

	res := h.discoverFull(t, tg)
	if res.Generation == nil || res.Result != v1alpha1.PassPartial {
		t.Fatalf("pass with a stopped kind = %+v, want partial with a generation (the hostname changed)", res)
	}
	if res.Coverage == nil || !slices.Equal(res.Coverage.KindsFailed, []string{"Sysctl"}) {
		t.Errorf("coverage = %+v, want Sysctl failed", res.Coverage)
	}
	if res.Objects == nil || len(res.Objects.Changed)+len(res.Objects.Removed)+len(res.Objects.Added) != 0 {
		t.Errorf("objects = %+v, want none changed: a failed kind keeps its objects", res.Objects)
	}
	g, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(g.Observation.KindsFailed, []string{"Sysctl"}) || len(g.Objects) != 1 {
		t.Errorf("generation 1: kindsFailed %v, objects %v", g.Observation.KindsFailed, keys(g.Objects))
	}
	if rec := h.record(t, 1, "Sysctl/vm.swappiness"); rec["status"].(map[string]any)["live"] != "60" {
		t.Errorf("the failed kind's object was replaced by what it printed before it stopped: %v", rec)
	}

	if p, err := h.store.LatestPass(t.Context(), "web-07"); err != nil || !slices.Equal(p.KindsFailed, []string{"Sysctl"}) {
		t.Errorf("pass kindsFailed = %v (%v), want Sysctl", p.KindsFailed, err)
	}

	// A missing tool fails the kind too: an error and no object.
	res = h.discoverFull(t, tg)
	if res.Coverage == nil || !slices.Equal(res.Coverage.KindsFailed, []string{"Sysctl"}) {
		t.Errorf("coverage with sysctl missing = %+v, want Sysctl failed", res.Coverage)
	}
}

func TestInvalidObjectFailsItsKind(t *testing.T) {
	h := newHarness(t)
	bad := testutil.Object{Kind: "Sysctl", ID: "vm.swappiness", Fields: [][2]string{{"live", "60"}, {"colour", "blue"}}}
	h.host("web-07", inventory(bad, sysctl("kernel.panic", "0")))
	res := h.discoverFull(t, target("web-07", nil))
	if res.Coverage == nil || !slices.Equal(res.Coverage.KindsFailed, []string{"Sysctl"}) {
		t.Fatalf("coverage = %+v, want Sysctl failed", res.Coverage)
	}
	found := false
	for _, e := range res.Errors {
		if e.Kind == "Sysctl" && e.Scope == "vm.swappiness" && strings.Contains(e.Message, "schema.json") {
			found = true
		}
		if strings.Contains(e.Message, "blue") {
			t.Errorf("an error repeats a value read on the host: %+v", e)
		}
	}
	if !found {
		t.Errorf("errors = %+v, want the invalid object named", res.Errors)
	}
}

func TestVolatileFieldsNeverCount(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = testKinds(t)
	content := []byte("127.0.0.1 localhost\n")
	h.host("web-07",
		inventory(fileObj("/etc/hosts", content, "2026-10-01T00:00:00Z")),
		contentResponse(testutil.Content{Path: "/etc/hosts", Data: content}),
		inventory(fileObj("/etc/hosts", content, "2026-10-25T10:00:00Z")),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	res := h.discoverFull(t, tg)
	if res.Result != v1alpha1.PassUnchanged {
		t.Errorf("a changed mtime gave %+v, want unchanged", res)
	}
	if res.Volatile == nil || res.Volatile.Objects["File//etc/hosts"]["mtime"] != "2026-10-25T10:00:00Z" {
		t.Errorf("volatile = %+v, want the new mtime shown", res.Volatile)
	}
	if res.Volatile.Facts["uptimeSeconds"] == nil || res.Volatile.Facts["updates.pending"] == nil {
		t.Errorf("volatile facts = %v", res.Volatile.Facts)
	}
	if _, ok := h.record(t, 0, "File//etc/hosts")["status"].(map[string]any)["mtime"]; ok {
		t.Error("the record stores a volatile field")
	}
}

func TestContentTwoPhases(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = testKinds(t)
	hosts := []byte("127.0.0.1 localhost\n10.0.0.9 db # a line only this file holds\n")
	big := bytes.Repeat([]byte("x"), 100<<10)
	edited := append(slices.Clone(hosts), []byte("10.0.0.10 cache\n")...)
	h.host("web-07",
		inventory(fileObj("/etc/hosts", hosts, "t1"), fileObj("/etc/big.conf", big, "t1"), fileObj("/etc/empty", nil, "t1")),
		contentResponse(testutil.Content{Path: "/etc/big.conf", Data: big}, testutil.Content{Path: "/etc/hosts", Data: hosts}),
		inventory(fileObj("/etc/hosts", hosts, "t2"), fileObj("/etc/big.conf", big, "t2"), fileObj("/etc/empty", nil, "t2")),
		inventory(fileObj("/etc/hosts", edited, "t3"), fileObj("/etc/big.conf", big, "t3"), fileObj("/etc/empty", nil, "t3")),
		contentResponse(testutil.Content{Path: "/etc/hosts", Data: edited}),
	)
	tg := target("web-07", nil)

	first := h.discoverFull(t, tg)
	if first.Generation == nil || first.Content == nil || first.Content.Files != 3 {
		t.Fatalf("first pass = %+v (content %+v), want generation 0 and 3 files fetched", first, first.Content)
	}
	calls := h.fake.Calls()
	if len(calls) != 2 || !bytes.Contains(calls[1].Script, []byte("lemano_content ")) {
		t.Fatalf("calls = %d, want the inventory and the content script", len(calls))
	}
	rec := h.record(t, 0, "File//etc/hosts")
	status := rec["status"].(map[string]any)
	if _, ok := status["sha256"]; ok {
		t.Error("the record keeps the plain SHA-256")
	}
	ref, _ := status["content"].(map[string]any)["ref"].(string)
	id, err := crypto.ParseKeyedHash(strings.TrimPrefix(ref, "blob:"))
	if err != nil || status["contentHash"] != id.String() || !strings.HasPrefix(status["sha256Mac"].(string), "hmac-sha256:") {
		t.Fatalf("status = %v, want contentHash, content.ref and sha256Mac", status)
	}
	got, err := h.store.Blob(t.Context(), id)
	if err != nil || !bytes.Equal(got, hosts) {
		t.Errorf("blob = %q, %v; want the file's content", got, err)
	}
	if bytes.Contains(h.storeBytes(t), []byte("a line only this file holds")) {
		t.Error("the store holds the content in plain text")
	}
	if empty := h.record(t, 0, "File//etc/empty")["status"].(map[string]any); empty["content"] == nil {
		t.Errorf("an empty file has no content stored: %v", empty)
	}

	// Nothing changed: no content script at all.
	second := h.discoverFull(t, tg)
	if second.Result != v1alpha1.PassUnchanged || second.Content != nil || len(h.fake.Calls()) != 3 {
		t.Errorf("second pass = %+v, calls %d; want unchanged and no content fetched", second, len(h.fake.Calls()))
	}

	// One file edited: only that file is fetched.
	third := h.discoverFull(t, tg)
	if third.Generation == nil || third.Content == nil || third.Content.Files != 1 {
		t.Fatalf("third pass = %+v, want generation 1 and one file fetched", third)
	}
	if last := h.fake.Calls()[4].Script; bytes.Count(last, []byte("\nlemano_content ")) != 1 {
		t.Errorf("the content script asks for %d files, want 1", bytes.Count(last, []byte("\nlemano_content ")))
	}
	if third.Objects == nil || !slices.Equal(third.Objects.Changed, []string{"File//etc/hosts"}) {
		t.Errorf("objects = %+v, want /etc/hosts changed", third.Objects)
	}
	// verify finds every record and every blob they refer to.
	v, err := h.eng.Verify(t.Context(), "web-07")
	if err != nil || !v.OK || v.Blobs != 4 {
		t.Errorf("verify = %+v, %v; want ok with 4 blobs (3 files, then the edited one)", v, err)
	}
}

func TestContentLimitAndCutOff(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = testKinds(t)
	small := []byte("small\n")
	big := bytes.Repeat([]byte("y"), 2048)
	cut := testutil.Stream{Contents: []testutil.Content{{Path: "/etc/small", Data: small}}, NoFooter: true}
	h.host("web-07",
		inventory(fileObj("/etc/small", small, "t"), fileObj("/etc/big", big, "t")),
		fake.Response{Stdout: cut.Bytes()},
		inventory(fileObj("/etc/small", small, "t"), fileObj("/etc/big", big, "t")),
		contentResponse(testutil.Content{Path: "/etc/small", Data: small}),
	)
	tg := target("web-07", nil)
	tg.Discovery.ContentLimit = 1024

	res := h.discoverFull(t, tg)
	if res.Result != v1alpha1.PassPartial || res.Generation != nil {
		t.Fatalf("cut-off content = %+v, want partial without a generation", res)
	}
	if calls := h.fake.Calls(); bytes.Contains(calls[1].Script, []byte(b64("/etc/big"))) {
		t.Error("a file over the limit was fetched")
	}
	res = h.discoverFull(t, tg)
	if res.Generation == nil {
		t.Fatalf("pass = %+v, want a generation", res)
	}
	st := h.record(t, 0, "File//etc/big")["status"].(map[string]any)
	if st["oversize"] != true || st["content"] != nil || st["sha256Mac"] == nil {
		t.Errorf("oversize file status = %v, want oversize, a keyed hash and no content", st)
	}
}

func TestContentChangedBetweenPhases(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = testKinds(t)
	before, after := []byte("before\n"), []byte("after, longer\n")
	h.host("web-07",
		inventory(fileObj("/etc/motd", before, "t")),
		contentResponse(testutil.Content{Path: "/etc/motd", Data: after}),
	)
	res := h.discoverFull(t, target("web-07", nil))
	if res.Result != v1alpha1.PassPartial || res.Generation == nil {
		t.Fatalf("pass = %+v, want partial with a generation", res)
	}
	st := h.record(t, 0, "File//etc/motd")["status"].(map[string]any)
	sum := sha256.Sum256(after)
	if st["size"] != float64(len(after)) || st["sha256Mac"] != h.store.BlobHash(sum[:]).String() {
		t.Errorf("status = %v, want the content read in phase 2", st)
	}
}

func TestExclusionsAndParkedCopies(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = testKinds(t)
	c := []byte("x\n")
	h.host("web-07",
		inventory(
			fileObj("/etc/ld.so.cache", c, "t"),
			fileObj("/etc/app/secret.key", c, "t"),
			fileObj("/etc/ssh/sshd_config", c, "t"),
			fileObj("/etc/ssh/sshd_config.dpkg-dist", c, "t"),
			fileObj("/etc/ssh/sshd_config.ucf-old", c, "t"),
			fileObj("/etc/orphan.rpmnew", c, "t"),
			fileObj("/etc/.git/config", c, "t"),
			// The machine's identity is a keyed fact, never a file.
			fileObj("/etc/machine-id", c, "t"),
			fileObj("/var/lib/dbus/machine-id", c, "t"),
		),
		contentResponse(testutil.Content{Path: "/etc/orphan.rpmnew", Data: c}, testutil.Content{Path: "/etc/ssh/sshd_config", Data: c}),
	)
	tg := target("web-07", nil)
	tg.Discovery.ExcludePaths = []string{"/etc/app"}
	res := h.discoverFull(t, tg)
	if res.Generation == nil {
		t.Fatalf("pass = %+v", res)
	}
	g, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	wantKeys := []string{"File//etc/orphan.rpmnew", "File//etc/ssh/sshd_config"}
	if got := keys(g.Objects); !slices.Equal(got, wantKeys) {
		t.Errorf("objects = %v, want %v", got, wantKeys)
	}
	st := h.record(t, 0, "File//etc/ssh/sshd_config")["status"].(map[string]any)
	want := []any{"/etc/ssh/sshd_config.dpkg-dist", "/etc/ssh/sshd_config.ucf-old"}
	if diff := cmp.Diff(want, st["parkedCopies"]); diff != "" {
		t.Errorf("parked copies (-want +got):\n%s", diff)
	}
}

func TestStepTimeoutInScript(t *testing.T) {
	h := newHarness(t)
	h.host("web-07", ok(testutil.DebianFacts("web-07")))
	tg := target("web-07", nil)
	tg.Connector.Timeouts.Command = 90 * time.Second
	tg.Connector.Timeouts.Pass = 7 * time.Minute
	h.discoverFull(t, tg)
	call := h.fake.Calls()[0]
	if call.Timeout != 7*time.Minute {
		t.Errorf("the script ran with timeout %v, want the pass timeout", call.Timeout)
	}
	if !bytes.Contains(call.Script, []byte("\nLEMANO_COMMAND_TIMEOUT=90\n")) || !bytes.Contains(call.Script, []byte("\nlemano_run Sysctl '")) {
		t.Error("the script does not carry the step timeout or the Sysctl step")
	}
}

func b64(s string) string {
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode([]byte(s))
	return strings.Trim(strings.TrimSpace(buf.String()), `"`)
}

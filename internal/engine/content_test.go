// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

// fileWithMode is a File object as the built-in kind reports it, with the
// given mode.
func fileWithMode(path, mode string, content []byte) testutil.Object {
	o := builtinFile(path, content)
	for i := range o.Fields {
		if o.Fields[i][0] == "mode" {
			o.Fields[i][1] = mode
		}
	}
	return o
}

// changedFile discovers one file twice, with old and then new content,
// and returns the harness: generation 0 holds the old content, 1 the new.
func changedFile(t *testing.T, tg targets.Target, path, mode string, oldContent, newContent []byte) *harness {
	return changedFileStored(t, tg, true, path, mode, oldContent, newContent)
}

// changedFileStored is changedFile for a target that stores the content or
// does not (stored false: the content script never runs).
func changedFileStored(t *testing.T, tg targets.Target, stored bool, path, mode string, oldContent, newContent []byte) *harness {
	t.Helper()
	h := newBuiltinHarness(t)
	responses := []fake.Response{inventory(fileWithMode(path, mode, oldContent))}
	if stored {
		responses = append(responses, contentResponse(testutil.Content{Path: path, Data: oldContent}))
	}
	responses = append(responses, inventory(fileWithMode(path, mode, newContent)))
	if stored {
		responses = append(responses, contentResponse(testutil.Content{Path: path, Data: newContent}))
	}
	h.host("web-07", responses...)
	h.discoverFull(t, tg)
	if second := h.discoverFull(t, tg); second.Generation == nil || *second.Generation != 1 {
		t.Fatalf("second pass = %+v, want generation 1", second)
	}
	return h
}

func (h *harness) diffContent(t *testing.T, mode v1alpha1.ContentMode) *v1alpha1.Diff {
	t.Helper()
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{Content: mode})
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	return d
}

const hostsOld = "127.0.0.1 localhost\n::1 localhost\n10.0.0.5 db\n"
const hostsNew = "127.0.0.1 localhost\n::1 localhost ip6-localhost\n10.0.0.5 db\n"

func TestContentDiffOfAWorldReadableFile(t *testing.T) {
	h := changedFile(t, target("web-07", nil), "/etc/hosts", "0644", []byte(hostsOld), []byte(hostsNew))
	for _, mode := range []v1alpha1.ContentMode{v1alpha1.ContentSafe, v1alpha1.ContentAll} {
		d := h.diffContent(t, mode)
		got, ok := d.Objects.Content["File//etc/hosts"]
		if !ok {
			t.Fatalf("mode %q: no content change among %v", mode, d.Objects.Content)
		}
		want := v1alpha1.ContentChange{
			Unified: "@@ -1,3 +1,3 @@\n 127.0.0.1 localhost\n-::1 localhost\n+::1 localhost ip6-localhost\n 10.0.0.5 db\n",
			Added:   1, Removed: 1,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("mode %q: content change (-want +got):\n%s", mode, diff)
		}
		// The fields stay what they were: the keyed hashes, for tools.
		var paths []string
		for _, f := range d.Objects.Fields["File//etc/hosts"] {
			paths = append(paths, f.Path)
		}
		if diff := cmp.Diff([]string{"/status/content/ref", "/status/contentHash", "/status/sha256Mac", "/status/size"}, paths); diff != "" {
			t.Errorf("mode %q: fields (-want +got):\n%s", mode, diff)
		}
	}
}

func TestContentIsAskedFor(t *testing.T) {
	h := changedFile(t, target("web-07", nil), "/etc/hosts", "0644", []byte(hostsOld), []byte(hostsNew))
	d := h.diffContent(t, v1alpha1.ContentNone)
	if d.Objects.Content != nil {
		t.Errorf("content = %v, want none when it is not asked for", d.Objects.Content)
	}
	if len(d.Objects.Fields["File//etc/hosts"]) == 0 {
		t.Error("the fields of the changed file are missing")
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("ip6-localhost")) {
		t.Errorf("the diff carries the content without being asked: %s", b)
	}
	if _, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{Content: "everything"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an unknown content mode gave %v, want ErrInvalid", err)
	}
}

func TestContentOfARestrictedFile(t *testing.T) {
	const secretOld = "db_password=hunter2-old\n"
	const secretNew = "db_password=hunter2-new\n"
	h := changedFile(t, target("web-07", nil), "/etc/app/secret.conf", "0600", []byte(secretOld), []byte(secretNew))

	d := h.diffContent(t, v1alpha1.ContentSafe)
	got := d.Objects.Content["File//etc/app/secret.conf"]
	if diff := cmp.Diff(v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownRestricted}, got); diff != "" {
		t.Errorf("safe mode (-want +got):\n%s", diff)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"hunter2-old", "hunter2-new"} {
		if bytes.Contains(b, []byte(marker)) {
			t.Errorf("safe mode: the result holds %q", marker)
		}
		if strings.Contains(h.logs.String(), marker) {
			t.Errorf("the logs hold %q", marker)
		}
		if bytes.Contains(h.storeBytes(t), []byte(marker)) {
			t.Errorf("the store holds %q in clear", marker)
		}
	}

	all := h.diffContent(t, v1alpha1.ContentAll).Objects.Content["File//etc/app/secret.conf"]
	if all.Reason != "" || !strings.Contains(all.Unified, "-db_password=hunter2-old\n+db_password=hunter2-new\n") {
		t.Errorf("all mode: %+v, want the lines that changed", all)
	}
	if strings.Contains(h.logs.String(), "hunter2") {
		t.Error("the logs hold the content of a restricted file after it was shown")
	}
}

func TestContentOfAFileThatWasRestrictedBefore(t *testing.T) {
	// Readable by everyone now, but not in the first generation: its
	// earlier content may hold secrets too.
	h := newBuiltinHarness(t)
	old, cur := []byte("token=old\n"), []byte("token=new\n")
	h.host("web-07",
		inventory(fileWithMode("/etc/app/token", "0640", old)),
		contentResponse(testutil.Content{Path: "/etc/app/token", Data: old}),
		inventory(fileWithMode("/etc/app/token", "0644", cur)),
		contentResponse(testutil.Content{Path: "/etc/app/token", Data: cur}),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	h.discoverFull(t, tg)
	got := h.diffContent(t, v1alpha1.ContentSafe).Objects.Content["File//etc/app/token"]
	if got.Reason != v1alpha1.ContentNotShownRestricted || got.Unified != "" {
		t.Errorf("content change = %+v, want restricted", got)
	}
}

// A crontab that everyone can read is where a command line with a
// password sits, which the Cron kind keeps sealed: its content is not
// shown either, unless secrets are asked for.
func TestContentOfAFileOfSecrets(t *testing.T) {
	const oldLine = "30 2 * * * root /usr/bin/backup --password hunter2-old\n"
	const newLine = "30 2 * * * root /usr/bin/backup --password hunter2-new\n"
	h := changedFile(t, target("web-07", nil), "/etc/cron.d/backup", "0644", []byte(oldLine), []byte(newLine))
	d := h.diffContent(t, v1alpha1.ContentSafe)
	got := d.Objects.Content["File//etc/cron.d/backup"]
	if diff := cmp.Diff(v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownSensitive}, got); diff != "" {
		t.Errorf("safe mode (-want +got):\n%s", diff)
	}
	if b, err := json.Marshal(d); err != nil || bytes.Contains(b, []byte("hunter2")) {
		t.Errorf("the result holds the password: %s (%v)", b, err)
	}
	all := h.diffContent(t, v1alpha1.ContentAll).Objects.Content["File//etc/cron.d/backup"]
	if !strings.Contains(all.Unified, "+"+newLine) {
		t.Errorf("all mode: %+v, want the lines that changed", all)
	}
}

func TestContentOfTheModeBits(t *testing.T) {
	for mode, want := range map[string]bool{
		"0644": true, "0640": false, "0600": false, "0604": true, "4755": true, "0000": false, "": false, "rw": false,
	} {
		if got := worldReadable(map[string]any{"mode": mode}); got != want {
			t.Errorf("worldReadable(%q) = %v, want %v", mode, got, want)
		}
	}
	if worldReadable(map[string]any{}) {
		t.Error("a record without a mode counts as world-readable")
	}
}

func TestContentOfAnExcludedFile(t *testing.T) {
	tg := target("web-07", nil)
	tg.Discovery.ContentExcludePaths = []string{"/etc/app"}
	h := changedFileStored(t, tg, false, "/etc/app/conf", "0644", []byte("a=1\n"), []byte("a=2\n"))
	for _, mode := range []v1alpha1.ContentMode{v1alpha1.ContentSafe, v1alpha1.ContentAll} {
		got := h.diffContent(t, mode).Objects.Content["File//etc/app/conf"]
		if diff := cmp.Diff(v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownExcluded}, got); diff != "" {
			t.Errorf("mode %q (-want +got):\n%s", mode, diff)
		}
	}
}

func TestContentOfAFileExcludedAfterItWasStored(t *testing.T) {
	// Both generations stored the content; the target then asked to keep
	// it out. The exclusion holds for the content already stored.
	h := changedFile(t, target("web-07", nil), "/etc/app/conf", "0644", []byte("a=1\n"), []byte("a=2\n"))
	if got := h.diffContent(t, v1alpha1.ContentSafe).Objects.Content["File//etc/app/conf"]; got.Unified == "" {
		t.Fatalf("content change = %+v, want the lines before the exclusion", got)
	}
	tg := target("web-07", nil)
	tg.Discovery.ContentExcludePaths = []string{"/etc/app/conf"}
	h.host("web-07",
		inventory(fileWithMode("/etc/app/conf", "0644", []byte("a=2\n"))),
	)
	h.discoverFull(t, tg)
	for _, mode := range []v1alpha1.ContentMode{v1alpha1.ContentSafe, v1alpha1.ContentAll} {
		got := h.diffContent(t, mode).Objects.Content["File//etc/app/conf"]
		if diff := cmp.Diff(v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownExcluded}, got); diff != "" {
			t.Errorf("mode %q (-want +got):\n%s", mode, diff)
		}
	}
}

func TestContentOfABinaryFile(t *testing.T) {
	h := changedFile(t, target("web-07", nil), "/etc/blob.bin", "0644", []byte{0x7f, 'E', 'L', 'F', 0, 1}, []byte{0x7f, 'E', 'L', 'F', 0, 2})
	for _, mode := range []v1alpha1.ContentMode{v1alpha1.ContentSafe, v1alpha1.ContentAll} {
		got := h.diffContent(t, mode).Objects.Content["File//etc/blob.bin"]
		if diff := cmp.Diff(v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownBinary}, got); diff != "" {
			t.Errorf("mode %q (-want +got):\n%s", mode, diff)
		}
	}
}

func TestContentOfAnOversizeFile(t *testing.T) {
	tg := target("web-07", nil)
	tg.Discovery.ContentLimit = 8
	h := changedFileStored(t, tg, false, "/etc/big.conf", "0644", []byte("0123456789 old\n"), []byte("0123456789 new\n"))
	for _, mode := range []v1alpha1.ContentMode{v1alpha1.ContentSafe, v1alpha1.ContentAll} {
		got := h.diffContent(t, mode).Objects.Content["File//etc/big.conf"]
		if diff := cmp.Diff(v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownNotStored}, got); diff != "" {
			t.Errorf("mode %q (-want +got):\n%s", mode, diff)
		}
	}
}

func TestContentOfAFileWhoseModeChangedAlone(t *testing.T) {
	h := newBuiltinHarness(t)
	c := []byte("same\n")
	h.host("web-07",
		inventory(fileWithMode("/etc/same", "0644", c)),
		contentResponse(testutil.Content{Path: "/etc/same", Data: c}),
		inventory(fileWithMode("/etc/same", "0600", c)),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	h.discoverFull(t, tg)
	d := h.diffContent(t, v1alpha1.ContentAll)
	if len(d.Objects.Changed) != 1 || len(d.Objects.Content) != 0 {
		t.Errorf("changed %v, content %v, want the file changed and no content change", d.Objects.Changed, d.Objects.Content)
	}
}

func TestLongContentDiffIsCut(t *testing.T) {
	var oldC, newC strings.Builder
	for i := range 500 {
		oldC.WriteString("old line " + strconv.Itoa(i) + "\n")
		newC.WriteString("new line " + strconv.Itoa(i) + "\n")
	}
	h := changedFile(t, target("web-07", nil), "/etc/long", "0644", []byte(oldC.String()), []byte(newC.String()))
	got := h.diffContent(t, v1alpha1.ContentSafe).Objects.Content["File//etc/long"]
	if lines := strings.Count(got.Unified, "\n"); lines != contentDiffLines {
		t.Errorf("the diff has %d lines, want %d", lines, contentDiffLines)
	}
	// One header, 500 removed and 500 added lines.
	if got.OmittedLines != 1001-contentDiffLines || got.Added != 500 || got.Removed != 500 {
		t.Errorf("omitted %d, added %d, removed %d, want %d, 500 and 500", got.OmittedLines, got.Added, got.Removed, 1001-contentDiffLines)
	}
}

func TestContentOfABaselineDiff(t *testing.T) {
	h := changedFile(t, target("web-07", nil), "/etc/hosts", "0644", []byte(hostsOld), []byte(hostsNew))
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07", Seq: ptr(int64(0))}); err != nil {
		t.Fatal(err)
	}
	d, err := h.eng.DiffBaseline(t.Context(), "web-07", -1, DiffOptions{Content: v1alpha1.ContentSafe})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Objects.Content["File//etc/hosts"]; !strings.Contains(got.Unified, "+::1 localhost ip6-localhost") {
		t.Errorf("content change = %+v, want the lines against the baseline", got)
	}
}

func ptr[T any](v T) *T { return &v }

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/testutil"
)

// packageFile is a File object of a package file, with packageModified
// set to modified, or left out when modified is "".
func packageFile(path string, content []byte, modified string) testutil.Object {
	sum := sha256.Sum256(content)
	fields := [][2]string{
		{"type", "file"}, {"owner", "root"}, {"group", "root"}, {"mode", "0644"},
		{"mtime", "1700000000"}, {"atime", "1700000001"},
		{"size", strconv.Itoa(len(content))}, {"sha256", hex.EncodeToString(sum[:])},
		{"ownership", "package"}, {"packageOwner", "openssh-server"},
	}
	if modified != "" {
		fields = append(fields, [2]string{"packageModified", modified})
	}
	return testutil.Object{Kind: "File", ID: path, Fields: fields}
}

// TestPackageCheckStoppedKeepsFlags: a pass whose package check did not
// finish keeps, from the earlier record, whether each package file it
// listed differs from its package, and keeps whole a changed package file
// outside the places walked, which only the check finds; both are named
// as not checked.
func TestPackageCheckStoppedKeepsFlags(t *testing.T) {
	h := newBuiltinHarness(t)
	ssh := []byte("SSHD_OPTS=-u0\n")
	tmp := []byte("d /run/x 0755 root root -\n")
	stopped := fake.Response{Stdout: testutil.Stream{
		Facts:      testutil.DebianFacts("web-07"),
		Objects:    []testutil.Object{packageFile("/etc/default/ssh", ssh, "")},
		KindErrors: []testutil.KindError{{Kind: "File", Scope: "verify", Message: "the package manager's check stopped after 5s"}},
	}.Bytes()}
	h.host("web-07",
		inventory(packageFile("/etc/default/ssh", ssh, "true"), packageFile("/usr/lib/tmpfiles.d/x.conf", tmp, "true")),
		contentResponse(testutil.Content{Path: "/etc/default/ssh", Data: ssh}, testutil.Content{Path: "/usr/lib/tmpfiles.d/x.conf", Data: tmp}),
		stopped,
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	second := h.discoverFull(t, tg)
	if second.Generation == nil || *second.Generation != 1 {
		t.Fatalf("second pass = %+v, want generation 1: the files are marked not checked", second)
	}
	if got := h.record(t, 1, "File//etc/default/ssh")["status"].(map[string]any)["packageModified"]; got != true {
		t.Errorf("packageModified = %v, want true kept", got)
	}
	if !cmp.Equal(h.record(t, 0, "File//usr/lib/tmpfiles.d/x.conf"), h.record(t, 1, "File//usr/lib/tmpfiles.d/x.conf")) {
		t.Error("the changed file outside the places walked was not kept whole")
	}
	g1, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []store.NotRead{
		{Kind: "File", Source: "/etc/default/ssh", PassID: second.PassID, Kept: store.KeptPackageCheck, Objects: []string{"File//etc/default/ssh"}},
		{Kind: "File", Source: "/usr/lib/tmpfiles.d/x.conf", PassID: second.PassID, Kept: store.KeptPackageCheck, Objects: []string{"File//usr/lib/tmpfiles.d/x.conf"}},
	}
	if diff := cmp.Diff(want, g1.Observation.NotRead); diff != "" {
		t.Errorf("notRead (-want +got):\n%s", diff)
	}
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Objects.Changed) != 0 || len(d.Objects.Removed) != 0 {
		t.Errorf("diff = %+v, want nothing changed or removed", d.Objects)
	}
}

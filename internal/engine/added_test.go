// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

// A file that holds credentials by its name is never fetched, and one
// whose content holds a private key is fetched, refused and kept with
// its metadata alone: neither keeps a hash nor a content, and neither
// makes the pass partial.
func TestCredentialsAreNeverKept(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = testKinds(t)
	key := []byte(strings.Repeat("-", 5) + "BEGIN OPENSSH PRIVATE KEY" + strings.Repeat("-", 5) + "\nnot a key\n")
	ok := []byte("Host web\n")
	h.host("web-07",
		inventory(fileObj("/home/a/.ssh/id_rsa", key, "t"), fileObj("/home/a/.ssh/deploy", key, "t"), fileObj("/home/a/.ssh/config", ok, "t")),
		contentResponse(testutil.Content{Path: "/home/a/.ssh/deploy", Data: key}, testutil.Content{Path: "/home/a/.ssh/config", Data: ok}),
	)
	tg := target("web-07", nil)
	tg.Discovery.IncludePaths = []string{"/home/a/.ssh"}
	res := h.discoverFull(t, tg)
	if res.Result != v1alpha1.PassChanged || res.Generation == nil {
		t.Fatalf("pass = %+v, want changed with a generation", res)
	}
	if calls := h.fake.Calls(); bytes.Contains(calls[1].Script, []byte(b64("/home/a/.ssh/id_rsa"))) {
		t.Error("a file that holds credentials by its name was fetched")
	}
	for _, p := range []string{"/home/a/.ssh/id_rsa", "/home/a/.ssh/deploy"} {
		st := h.record(t, 0, "File/"+p)["status"].(map[string]any)
		if st["credentials"] != true || st["sha256Mac"] != nil || st["content"] != nil || st["contentHash"] != nil {
			t.Errorf("%s: status = %v, want credentials and no hash or content", p, st)
		}
	}
	if st := h.record(t, 0, "File//home/a/.ssh/config")["status"].(map[string]any); st["content"] == nil || st["credentials"] != nil {
		t.Errorf("config: status = %v, want its content", st)
	}
	got := h.passErrors(t)
	if got["/home/a/.ssh/deploy"] != discovery.ReasonCredentials {
		t.Errorf("errors = %v, want the refused content counted as %s", got, discovery.ReasonCredentials)
	}
	c, err := h.eng.Contents(t.Context(), v1alpha1.ContentsRequest{Name: "web-07", Content: v1alpha1.ContentAll, Paths: []string{"/home/a/.ssh/id_rsa", "/home/a/.ssh/deploy"}})
	if err != nil {
		t.Fatal(err)
	}
	for p, fc := range c.Files {
		if fc.Reason != v1alpha1.ContentNotShownCredentials || fc.Data != nil {
			t.Errorf("content of %s = %+v, want refused as credentials", p, fc)
		}
	}
}

// The files a target adds are bound in size and number: past either, a
// file keeps its metadata (size) or is left out (number), counted with
// the reason overLimit, and the pass stays complete. A file of a default
// place is not counted.
func TestAddedFileLimits(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = testKinds(t)
	small, big := []byte("ab\n"), []byte("0123456789\n")
	h.host("web-07",
		inventory(fileObj("/home/a/x", small, "t"), fileObj("/home/b/y", big, "t"), fileObj("/home/c/z", small, "t"), fileObj("/etc/e", big, "t")),
		contentResponse(testutil.Content{Path: "/home/a/x", Data: small}, testutil.Content{Path: "/etc/e", Data: big}),
	)
	tg := target("web-07", nil)
	tg.Discovery.IncludePaths = []string{"/home/*"}
	tg.Discovery.AddedFileCount = 2
	tg.Discovery.AddedFileLimit = 4
	res := h.discoverFull(t, tg)
	if res.Result != v1alpha1.PassChanged || res.Generation == nil {
		t.Fatalf("pass = %+v, want changed with a generation", res)
	}
	g, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g.Objects["File//home/c/z"]; ok {
		t.Error("a file past the number of added files was kept")
	}
	if st := h.record(t, 0, "File//home/b/y")["status"].(map[string]any); st["oversize"] != true || st["content"] != nil {
		t.Errorf("large added file: status = %v, want oversize without content", st)
	}
	if st := h.record(t, 0, "File//etc/e")["status"].(map[string]any); st["content"] == nil {
		t.Errorf("file of a default place: status = %v, want its content", st)
	}
	got := h.passErrors(t)
	if got["/home/b/y"] != discovery.ReasonOverLimit || got["added files"] != discovery.ReasonOverLimit {
		t.Errorf("errors = %v, want both limits counted as %s", got, discovery.ReasonOverLimit)
	}
}

// passErrors returns the reason of each error of the target's latest
// pass, by scope.
func (h *harness) passErrors(t *testing.T) map[string]string {
	t.Helper()
	pass, err := h.store.LatestPass(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range pass.Errors {
		out[e.Scope] = e.Reason
	}
	return out
}

// The users named after a first pass are the ordinary ones with a home
// that no path the target adds reaches.
func TestUsersNotRead(t *testing.T) {
	user := func(name, home string, system bool) discovery.Object {
		return discovery.Object{Kind: "User", ID: name, Status: map[string]any{"home": home, "system": system}}
	}
	doc := &discovery.Document{Objects: []discovery.Object{
		user("root", "/root", true), user("daemon", "/usr/sbin", true),
		user("bob", "/home/bob", false), user("alice", "/home/alice", false),
		user("carol", "/srv/carol", false), user("nobody2", "/", false), user("svc", "/etc/svc", false),
	}}
	p := &pass{addedList: []string{"/srv/*/.profile"}}
	if got, want := p.usersNotRead(doc), []string{"alice", "bob"}; !slices.Equal(got, want) {
		t.Errorf("usersNotRead = %v, want %v", got, want)
	}
}

// The users' files a target names are found in each named user's home,
// as the pass read it, and marked added with the folders on their way;
// another user's files and the default places are not.
func TestUserFilesAreAdded(t *testing.T) {
	tg := target("web-07", nil)
	tg.Discovery.UserFiles = targets.UserFiles{Users: []string{"alice"}, NoPreset: true, Paths: []string{".ssh/config", ".config/*/config"}}
	p := &pass{target: tg}
	doc := &discovery.Document{Objects: []discovery.Object{
		{Kind: "User", ID: "alice", Status: map[string]any{"home": "/srv/alice", "system": false}},
		{Kind: "User", ID: "bob", Status: map[string]any{"home": "/home/bob", "system": false}},
	}}
	p.addedList = p.addedPaths(doc)
	if want := []string{"/srv/alice/.ssh/config", "/srv/alice/.config/*/config"}; !slices.Equal(p.addedList, want) {
		t.Fatalf("addedPaths = %v, want %v", p.addedList, want)
	}
	file := func(id, typ string) discovery.Object {
		return discovery.Object{Kind: discovery.ContentKind, ID: id, Status: map[string]any{"type": typ}}
	}
	objs := []discovery.Object{
		file("/srv/alice/.ssh", "dir"), file("/srv/alice/.ssh/config", "file"), file("/srv/alice/.ssh/other", "file"),
		file("/srv/alice/.config", "dir"), file("/srv/alice/.config/git", "dir"), file("/srv/alice/.config/git/config", "file"),
		file("/home/bob/.ssh/config", "file"), file("/etc/hosts", "file"),
	}
	p.markAdded(objs)
	for _, o := range objs {
		want := strings.HasPrefix(o.ID, "/srv/alice/") && o.ID != "/srv/alice/.ssh/other"
		if got := o.Status["added"] == true; got != want {
			t.Errorf("%s: added = %v, want %v", o.ID, got, want)
		}
	}
	if got := p.usersNotRead(doc); !slices.Equal(got, []string{"bob"}) {
		t.Errorf("usersNotRead = %v, want bob alone", got)
	}
}

// The hint leaves out the account the target logs in as, whatever its
// name.
func TestUsersNotReadLeavesOutTheLogin(t *testing.T) {
	doc := &discovery.Document{Objects: []discovery.Object{
		{Kind: "User", ID: "ops", Status: map[string]any{"home": "/home/user", "system": false}},
		{Kind: "User", ID: "alice", Status: map[string]any{"home": "/home/alice", "system": false}},
	}}
	p := &pass{}
	p.ct.User = "ops"
	if got := p.usersNotRead(doc); !slices.Equal(got, []string{"alice"}) {
		t.Errorf("usersNotRead = %v, want alice alone", got)
	}
}

// A user userFiles names that the host does not have is reported, with
// a stable reason, and does not make the pass partial; nothing is said
// when the User kind was not read.
func TestMissingUserFilesUser(t *testing.T) {
	tg := target("web-07", nil)
	tg.Discovery.UserFiles = targets.UserFiles{Users: []string{"alice", "ghost"}}
	doc := &discovery.Document{
		Coverage: &discovery.Coverage{KindsRead: []string{"User"}},
		Objects:  []discovery.Object{{Kind: "User", ID: "alice", Status: map[string]any{"home": "/home/alice"}}},
	}
	p := &pass{target: tg}
	p.noteMissingUsers(doc)
	if len(p.rec.Errors) != 1 {
		t.Fatalf("errors = %+v, want one for ghost", p.rec.Errors)
	}
	if e := p.rec.Errors[0]; e.Scope != "userFiles/ghost" || e.Reason != discovery.ReasonNoSuchUser || !e.Accepted {
		t.Errorf("error = %+v, want ghost named with reason %s, accepted", e, discovery.ReasonNoSuchUser)
	}
	q := &pass{target: tg}
	doc.Coverage.KindsRead = nil
	q.noteMissingUsers(doc)
	if len(q.rec.Errors) != 0 {
		t.Errorf("errors = %+v without the User kind read, want none", q.rec.Errors)
	}
}

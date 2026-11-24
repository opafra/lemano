// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/testutil"
)

func sysctlFile(key, live, persisted, file string) testutil.Object {
	return testutil.Object{Kind: "Sysctl", ID: key, Fields: [][2]string{
		{"live", live}, {"persisted", persisted}, {"source", file},
		{"sources.0.file", file}, {"sources.0.value", persisted},
	}}
}

// pkg is a Package object; a field in extra replaces the default one.
func pkg(name string, extra ...[2]string) testutil.Object {
	fields := [][2]string{{"version", "1.0"}, {"arch", "amd64"}, {"state", "installed"}}
	for _, e := range extra {
		i := slices.IndexFunc(fields, func(f [2]string) bool { return f[0] == e[0] })
		if i < 0 {
			fields = append(fields, e)
		} else {
			fields[i] = e
		}
	}
	return testutil.Object{Kind: "Package", ID: name, Fields: fields}
}

// listedIDs returns the kind/identity of the listed objects.
func listedIDs(l *v1alpha1.ObjectList) []string {
	var out []string
	for _, it := range l.Items {
		out = append(out, it.Kind+"/"+it.ID)
	}
	return out
}

func readableObjects(t *testing.T, h *harness, kind string) *v1alpha1.ObjectList {
	t.Helper()
	l, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Kind: kind, Readable: true, IncludeStatus: true})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func kindSummary(t *testing.T, s *v1alpha1.StateSummary, kind string) v1alpha1.KindSummary {
	t.Helper()
	if s == nil {
		t.Fatal("no summary")
	}
	for _, k := range s.Kinds {
		if k.Kind == kind {
			return k
		}
	}
	t.Fatalf("summary has no %s: %+v", kind, s)
	return v1alpha1.KindSummary{}
}

// TestReadableSysctl checks which kernel parameters a readable state lists:
// those a file of the administrator sets, those not at the value the
// files set, and those with no file whose value changed since the first
// generation; the others are counted.
func TestReadableSysctl(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07",
		inventory(
			sysctlFile("net.admin", "1", "1", "/etc/sysctl.d/10-a.conf"),
			sysctlFile("net.vendor", "1", "1", "/usr/lib/sysctl.d/50-default.conf"),
			sysctlFile("net.stale", "2", "1", "/usr/lib/sysctl.d/50-default.conf"),
			sysctl("net.moved", "1"),
			sysctl("net.still", "1"),
		),
		inventory(
			sysctlFile("net.admin", "1", "1", "/etc/sysctl.d/10-a.conf"),
			sysctlFile("net.vendor", "1", "1", "/usr/lib/sysctl.d/50-default.conf"),
			sysctlFile("net.stale", "2", "1", "/usr/lib/sysctl.d/50-default.conf"),
			sysctl("net.moved", "2"),
			sysctl("net.still", "1"),
		),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)

	l := readableObjects(t, h, "")
	if got, want := listedIDs(l), []string{"Sysctl/net.admin", "Sysctl/net.stale"}; !slices.Equal(got, want) {
		t.Errorf("first generation lists %v, want %v: a parameter nothing changed is counted, however it got its value", got, want)
	}
	h.discoverFull(t, tg)
	l = readableObjects(t, h, "")
	if got, want := listedIDs(l), []string{"Sysctl/net.admin", "Sysctl/net.moved", "Sysctl/net.stale"}; !slices.Equal(got, want) {
		t.Errorf("second generation lists %v, want %v", got, want)
	}
	if k := kindSummary(t, l.Summary, "Sysctl"); k.Listed != 3 || k.Counted != 2 || !strings.Contains(k.Rule, "/usr/local/lib") {
		t.Errorf("summary = %+v, want 3 listed, 2 counted and the rule", k)
	}
	// Nothing is left out without being counted.
	all, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07"})
	if err != nil || len(all.Items) != 5 || all.Summary != nil {
		t.Errorf("without Readable: %d items, summary %+v, %v; want all 5 and no summary", len(all.Items), all.Summary, err)
	}
}

// TestReadablePackage checks that a package installed by hand is listed
// and one installed with the system, or as a dependency, is counted.
func TestReadablePackage(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		pkg("nginx", [2]string{"manual", "true"}, [2]string{"installedWithSystem", "false"}),
		pkg("bash", [2]string{"manual", "true"}, [2]string{"installedWithSystem", "true"}),
		pkg("libssl3", [2]string{"manual", "false"}, [2]string{"installedWithSystem", "false"}),
		pkg("curl", [2]string{"manual", "false"}, [2]string{"held", "true"}),
		pkg("old", [2]string{"manual", "false"}, [2]string{"state", "config-files"}),
	))
	h.discoverFull(t, target("web-07", nil))
	l := readableObjects(t, h, "Package")
	if got, want := listedIDs(l), []string{"Package/curl", "Package/nginx", "Package/old"}; !slices.Equal(got, want) {
		t.Errorf("lists %v, want %v", got, want)
	}
	if k := kindSummary(t, l.Summary, "Package"); k.Listed != 3 || k.Counted != 2 || k.Rule == "" {
		t.Errorf("summary = %+v", k)
	}
}

// TestReadableAlwaysListsDrift checks that a counted object is listed once
// it differs from the baseline or has a condition, and that an object the
// baseline has and the generation lacks is counted as missing.
func TestReadableAlwaysListsDrift(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07",
		inventory(
			pkg("libssl3", [2]string{"manual", "false"}),
			pkg("libc6", [2]string{"manual", "false"}),
			pkg("gone", [2]string{"manual", "false"}),
			sysctlFile("net.vendor", "1", "1", "/usr/lib/sysctl.d/50-default.conf"),
		),
		inventory(
			pkg("libssl3", [2]string{"manual", "false"}),
			pkg("libc6", [2]string{"manual", "false"}, [2]string{"version", "2.0"}),
			testutil.Object{Kind: "Sysctl", ID: "net.vendor", Fields: [][2]string{
				{"live", "1"}, {"persisted", "1"}, {"source", "/usr/lib/sysctl.d/90-b.conf"},
				{"sources.0.file", "/usr/lib/sysctl.d/50-default.conf"}, {"sources.0.value", "0"},
				{"sources.1.file", "/usr/lib/sysctl.d/90-b.conf"}, {"sources.1.value", "1"},
			}},
		),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"}); err != nil {
		t.Fatal(err)
	}
	h.discoverFull(t, tg)

	l := readableObjects(t, h, "")
	if got, want := listedIDs(l), []string{"Package/libc6", "Sysctl/net.vendor"}; !slices.Equal(got, want) {
		t.Errorf("lists %v, want %v: libc6 changed since the baseline, net.vendor has a condition, libssl3 is counted", got, want)
	}
	if l.Summary.MissingFromBaseline != 1 {
		t.Errorf("missing from baseline = %d, want 1 (the package that is gone)", l.Summary.MissingFromBaseline)
	}
	if k := kindSummary(t, l.Summary, "Package"); k.Listed != 1 || k.Counted != 1 {
		t.Errorf("package summary = %+v, want 1 listed and 1 counted", k)
	}
	// Narrowed to the flagged objects, nothing is counted.
	f, err := h.eng.Objects(t.Context(), v1alpha1.ObjectsRequest{Name: "web-07", Readable: true, Flagged: true})
	if err != nil || f.Summary != nil || len(f.Items) != 1 {
		t.Errorf("flagged = %d items, summary %+v, %v", len(f.Items), f.Summary, err)
	}
}

// TestReadableState checks that a readable state carries a summary, drops
// the engine's fields, empty lists and false flags, keeps the false flags
// that tell a check from a failed one, and leaves the full sshd settings
// to the complete state.
func TestReadableState(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		pkg("nginx", [2]string{"manual", "true"}, [2]string{"held", "false"}),
		builtinFile("/etc/app/app.conf", []byte("a=1\n"), [2]string{"packageModified", "false"}),
	), contentResponse(testutil.Content{Path: "/etc/app/app.conf", Data: []byte("a=1\n")}))
	h.discoverFull(t, target("web-07", nil))

	r, err := h.eng.State(t.Context(), v1alpha1.StateRequest{Name: "web-07", Readable: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.Summary == nil || r.Summary.All != "lemano state pull web-07 --all" {
		t.Errorf("summary = %+v", r.Summary)
	}
	if r.Facts == nil || r.Facts.SSH == nil || r.Facts.SSH.Effective != nil || r.Facts.SSH.PermitRootLogin == "" {
		t.Errorf("facts.ssh = %+v, want the summary fields without the effective settings", r.Facts.SSH)
	}
	for _, it := range r.Items {
		switch it.Kind + "/" + it.ID {
		case "Package/nginx":
			if _, ok := it.Status["held"]; ok {
				t.Errorf("a false flag is kept: %v", it.Status)
			}
		case "File//etc/app/app.conf":
			if v, ok := it.Status["packageModified"]; !ok || v != false {
				t.Errorf("packageModified = %v, %v; want false kept", v, ok)
			}
			for _, name := range []string{"sha256Mac", "contentHash", "content"} {
				if _, ok := it.Status[name]; ok {
					t.Errorf("file status keeps %s", name)
				}
			}
		}
	}

	full, err := h.eng.State(t.Context(), v1alpha1.StateRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	if full.Summary != nil || full.Facts.SSH.Effective == nil {
		t.Errorf("complete state: summary %+v, ssh %+v", full.Summary, full.Facts.SSH)
	}
	for _, it := range full.Items {
		if it.Kind == "File" && it.Status["sha256Mac"] == nil {
			t.Errorf("the complete state lacks sha256Mac: %v", it.Status)
		}
	}
}

// TestReadableFileRules checks which files a state lists.
func TestReadableFileRules(t *testing.T) {
	file := func(ownership string, extra ...string) map[string]any {
		s := map[string]any{"type": "file", "ownership": ownership}
		for _, e := range extra {
			s[e] = true
		}
		return s
	}
	link := func() map[string]any { return map[string]any{"type": "symlink", "ownership": "none"} }
	modified := file("package")
	modified["packageModified"] = true
	unchanged := file("package")
	unchanged["packageModified"] = false
	unchecked := file("package")
	for _, c := range []struct {
		name   string
		id     string
		status map[string]any
		want   bool
	}{
		{"unowned file", "/etc/app/app.conf", file("none"), true},
		{"package file that differs", "/etc/ssh/sshd_config", modified, true},
		{"package file that matches", "/etc/ssh/moduli", unchanged, false},
		{"package file not verified against its package", "/etc/ssh/moduli", unchecked, false},
		{"directory", "/etc/app", map[string]any{"type": "dir"}, false},
		{"added directory", "/etc/app", map[string]any{"type": "dir", "added": true}, true},
		{"alternatives link", "/etc/alternatives/awk", link(), false},
		{"unit link", "/etc/systemd/system/multi-user.target.wants/nginx.service", link(), false},
		{"other link", "/etc/localtime", link(), true},
		{"file in a place of links", "/etc/alternatives/notes", file("none"), true},
		{"missing package file", "/etc/x", map[string]any{"type": "missing", "ownership": "package"}, true},
	} {
		if got := fileListed(c.id, c.status); got != c.want {
			t.Errorf("%s: listed = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestFileRuleNamesUnverifiedFiles checks that the summary says that
// package files not verified against their package are counted.
func TestFileRuleNamesUnverifiedFiles(t *testing.T) {
	if !strings.Contains(countingRules["File"], "not verified against its package") {
		t.Errorf("the File rule = %q", countingRules["File"])
	}
}

// TestReadableAccountRules checks the service, user and group rules.
func TestReadableAccountRules(t *testing.T) {
	for _, c := range []struct {
		name string
		got  bool
		want bool
	}{
		{"enabled service", serviceListed(map[string]any{"unitFileState": "enabled", "activeState": "inactive"}), true},
		{"running static service", serviceListed(map[string]any{"unitFileState": "static", "activeState": "active"}), true},
		{"failed service", serviceListed(map[string]any{"unitFileState": "static", "activeState": "failed"}), true},
		{"service under /etc", serviceListed(map[string]any{"unitFileState": "disabled", "activeState": "inactive", "fragmentPath": "/etc/systemd/system/a.service"}), true},
		{"service with a drop-in under /etc", serviceListed(map[string]any{"unitFileState": "static", "activeState": "inactive", "fragmentPath": "/lib/systemd/system/a.service", "dropIns": []any{"/etc/systemd/system/a.service.d/o.conf"}}), true},
		{"idle static service", serviceListed(map[string]any{"unitFileState": "static", "activeState": "inactive", "fragmentPath": "/lib/systemd/system/a.service"}), false},
		{"ordinary user", userListed(map[string]any{"system": false, "shell": "/bin/bash"}), true},
		{"system user without a login", userListed(map[string]any{"system": true, "shell": "/usr/sbin/nologin", "hasPassword": false}), false},
		{"system user with a shell", userListed(map[string]any{"system": true, "shell": "/bin/bash"}), true},
		{"system user with a password", userListed(map[string]any{"system": true, "shell": "/bin/false", "hasPassword": true}), true},
		{"system user with the default shell", userListed(map[string]any{"system": true, "shell": ""}), true},
		{"ordinary group", groupListed(map[string]any{"gid": int64(1000), "system": false}), true},
		{"system group", groupListed(map[string]any{"gid": int64(33), "system": true}), false},
		{"system group with members", groupListed(map[string]any{"gid": int64(27), "system": true, "members": []any{"alice"}}), true},
		{"group recorded without the flag", groupListed(map[string]any{"gid": int64(33)}), true},
	} {
		if c.got != c.want {
			t.Errorf("%s: listed = %v, want %v", c.name, c.got, c.want)
		}
	}
}

// TestReadableMarksSensitiveValues checks that a sensitive value is shown
// as a marker, not as its keyed hash, and that the status is not changed.
func TestReadableMarksSensitiveValues(t *testing.T) {
	set, err := kinds.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("Cron")
	status := map[string]any{"command": "hmac-sha256:abc", "user": "root", "env": map[string]any{}, "enabled": false}
	got := readable(k, "Cron", status)
	if got["command"] != sensitiveMarker || got["user"] != "root" {
		t.Errorf("readable = %v", got)
	}
	if _, ok := got["env"]; ok {
		t.Errorf("an empty map is kept: %v", got)
	}
	if _, ok := got["enabled"]; ok {
		t.Errorf("a false flag is kept: %v", got)
	}
	if status["command"] != "hmac-sha256:abc" {
		t.Errorf("the status was changed: %v", status)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/testutil"
)

const cronSecretCommand = "curl -u admin:hunter2 https://example.org/ping" //nolint:gosec // G101: a fake secret the test looks for

func declCron() testutil.Object {
	return testutil.Object{Kind: "Cron", ID: "alice/" + strings.Repeat("a", 64), Fields: [][2]string{
		{"source", "usercrontab"}, {"user", "alice"}, {"file", "/var/spool/cron/crontabs/alice"},
		{"schedule", "*/5 * * * *"}, {"command", cronSecretCommand},
	}}
}

func declarationObjects(version string) []testutil.Object {
	return []testutil.Object{
		pkg("nginx", [2]string{"version", version}, [2]string{"manual", "true"}, [2]string{"installedWithSystem", "false"}, [2]string{"held", "true"}),
		pkg("dep", [2]string{"manual", "false"}),
		{Kind: "Service", ID: "nginx.service", Fields: [][2]string{
			{"loadState", "loaded"}, {"activeState", "active"}, {"unitFileState", "enabled"}, {"fragmentPath", "/etc/systemd/system/nginx.service"},
		}},
		{Kind: "Group", ID: "alice", Fields: [][2]string{{"gid", "1000"}, {"system", "false"}}},
		{Kind: "User", ID: "alice", Fields: [][2]string{
			{"uid", "1000"}, {"gid", "1000"}, {"home", "/home/alice"}, {"shell", "/bin/bash"}, {"system", "false"},
			{"locked", "false"}, {"hasPassword", "true"}, {"emptyPassword", "false"}, {"groups.0", "sudo"},
		}},
		sysctlFile("net.core.somaxconn", "4096", "4096", "/etc/sysctl.d/10-a.conf"),
		declCron(),
		fileWithMode("/etc/app/app.conf", "0644", []byte("a=1\nb=2\n")),
		fileWithMode("/etc/app/private.conf", "0600", []byte("x=1\n")),
		fileWithMode("/etc/app/big.conf", "0644", []byte(strings.Repeat("0123456789\n", 40))),
	}
}

func declarationContents() fake.Response {
	return contentResponse(
		testutil.Content{Path: "/etc/app/app.conf", Data: []byte("a=1\nb=2\n")},
		testutil.Content{Path: "/etc/app/private.conf", Data: []byte("x=1\n")},
		testutil.Content{Path: "/etc/app/big.conf", Data: []byte(strings.Repeat("0123456789\n", 40))},
	)
}

func declarationHarness(t *testing.T) *harness {
	t.Helper()
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(declarationObjects("1.22.1-9")...), declarationContents())
	h.discoverFull(t, target("web-07", nil))
	return h
}

// resources are the resources of a declaration with each group's defaults
// written into them, as a reader applies them.
func resources(d *v1alpha1.Declaration) []v1alpha1.DeclaredResource {
	var out []v1alpha1.DeclaredResource
	for _, g := range d.Spec.Resources {
		out = append(out, g.Expand()...)
	}
	return out
}

func resourceOf(t *testing.T, d *v1alpha1.Declaration, kind, name string) v1alpha1.DeclaredResource {
	t.Helper()
	for _, r := range resources(d) {
		if r.Kind == kind && r.Name == name {
			return r
		}
	}
	t.Fatalf("no %s %s among %d resources", kind, name, len(resources(d)))
	return v1alpha1.DeclaredResource{}
}

// A declaration holds only the fields a kind declares, without the
// values at their defaults and without anything observed.
func TestDeclarationFieldsPerKind(t *testing.T) {
	h := declarationHarness(t)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatalf("Declaration: %v", err)
	}
	if d.Kind != v1alpha1.KindSpec || d.Metadata.Name != "web-07" || len(d.Spec.Targets.Names) != 1 {
		t.Errorf("document = %+v", d.TypeMeta)
	}
	for _, c := range []struct {
		kind, name string
		want       map[string]any
	}{
		{"Package", "nginx", map[string]any{"version": "1.22.1-9", "hold": true}},
		{"Service", "nginx.service", map[string]any{"state": "running", "enabled": true}},
		{"Group", "alice", map[string]any{"gid": int64(1000)}},
		{"User", "alice", map[string]any{"uid": int64(1000), "group": "alice", "groups": []any{"sudo"}, "shell": "/bin/bash", "home": "/home/alice", "locked": false}},
		{"Sysctl", "net.core.somaxconn", map[string]any{"value": "4096"}},
	} {
		got := resourceOf(t, d, c.kind, c.name).Spec
		if diff := cmp.Diff(c.want, got); diff != "" {
			t.Errorf("%s %s (-want +got):\n%s", c.kind, c.name, diff)
		}
	}
	if _, ok := resourceOf(t, d, "Package", "nginx").Spec["manual"]; ok {
		t.Errorf("a package asked for by hand, the default, is written: %v", resourceOf(t, d, "Package", "nginx").Spec)
	}
	// A package installed as a dependency is counted, not declared.
	for _, r := range resources(d) {
		if r.Name == "dep" {
			t.Errorf("a dependency is declared: %+v", r)
		}
	}
}

// A sensitive value is left out, and a comment says which.
func TestDeclarationLeavesOutSensitiveValues(t *testing.T) {
	h := declarationHarness(t)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	var cron v1alpha1.DeclaredResource
	for _, r := range resources(d) {
		if r.Kind == "Cron" {
			cron = r
		}
	}
	if _, ok := cron.Spec["command"]; ok {
		t.Errorf("cron command written: %v", cron.Spec)
	}
	if !strings.Contains(strings.Join(cron.Comments, "\n"), "command left out") {
		t.Errorf("no comment names the command: %v", cron.Comments)
	}
	if cron.Spec["minute"] != "*/5" || cron.Spec["user"] != "alice" || cron.Spec["location"] != nil {
		t.Errorf("cron schedule = %v", cron.Spec)
	}
	b, _ := json.Marshal(d)
	all := string(b) + strings.Join(d.Head, "\n")
	for _, r := range resources(d) {
		all += strings.Join(r.Comments, "\n")
	}
	for _, secret := range []string{"hunter2", "hmac-sha256", cronSecretCommand} {
		if strings.Contains(all, secret) {
			t.Errorf("the declaration holds %q", secret)
		}
	}
}

// Content is part of a small, readable, text file's resource; a file
// that may hold a secret, or is too large, is written without it and a
// comment gives the reason.
func TestDeclarationContent(t *testing.T) {
	h := declarationHarness(t)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07", InlineLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	app := resourceOf(t, d, "File", "/etc/app/app.conf")
	if app.Spec["content"] != "a=1\nb=2\n" || app.Spec["owner"] != "root" || app.Spec["mode"] != "0644" {
		t.Errorf("app.conf = %v", app.Spec)
	}
	if got := strings.Join(resourceOf(t, d, "File", "/etc/app/private.conf").Comments, "\n"); !strings.Contains(got, "content not written: the file may hold secrets, it is not world-readable") {
		t.Errorf("private.conf comments = %q", got)
	}
	if got := resourceOf(t, d, "File", "/etc/app/private.conf").Spec; got["content"] != nil || got["source"] != nil {
		t.Errorf("private.conf has content: %v", got)
	}
	if got := strings.Join(resourceOf(t, d, "File", "/etc/app/big.conf").Comments, "\n"); !strings.Contains(got, "larger than the limit") {
		t.Errorf("big.conf comments = %q", got)
	}
	if d.Files != nil {
		t.Errorf("files given without a request: %v", d.Files)
	}
}

// With Files, the content is given beside the document and the resource
// names it as its source; nothing is inlined.
func TestDeclarationFiles(t *testing.T) {
	h := declarationHarness(t)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07", Files: true})
	if err != nil {
		t.Fatal(err)
	}
	app := resourceOf(t, d, "File", "/etc/app/app.conf")
	if app.Spec["source"] != "files/etc/app/app.conf" || app.Spec["content"] != nil {
		t.Errorf("app.conf = %v", app.Spec)
	}
	if got := string(d.Files["files/etc/app/app.conf"]); got != "a=1\nb=2\n" {
		t.Errorf("file = %q", got)
	}
	if len(d.Files) != 2 {
		t.Errorf("files = %d, want app.conf and big.conf (default limit): %v", len(d.Files), d.Files)
	}
	if _, ok := d.Files["files/etc/app/private.conf"]; ok {
		t.Error("a restricted file's content is written")
	}
}

// A resource that differs from the baseline says in which generation it
// changed and, when recorded, by whom.
func TestDeclarationNamesWhatChanged(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07",
		inventory(declarationObjects("1.22.1-9")...), declarationContents(),
		inventory(declarationObjects("1.24.0-1")...), declarationContents(),
	)
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	if _, err := h.eng.Baseline(t.Context(), v1alpha1.BaselineRequest{Name: "web-07"}); err != nil {
		t.Fatal(err)
	}
	h.discoverFull(t, tg)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Metadata.Annotations["lemano.dev/generated-from"]; !strings.HasPrefix(got, "web-07, generation 1 (") || !strings.HasSuffix(got, "baseline generation 0") {
		t.Errorf("generated-from = %q", got)
	}
	nginx := resourceOf(t, d, "Package", "nginx")
	if len(nginx.Comments) != 1 || !strings.HasPrefix(nginx.Comments[0], "changed in generation 1") {
		t.Errorf("nginx comments = %v", nginx.Comments)
	}
	if got := resourceOf(t, d, "Service", "nginx.service").Comments; len(got) != 0 {
		t.Errorf("an unchanged service has comments: %v", got)
	}
}

// The head says what was listed and what was counted, with each rule.
func TestDeclarationHead(t *testing.T) {
	h := declarationHarness(t)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Join(d.Head, "\n")
	for _, want := range []string{"Declaration of the ", "counted, not listed", "Package 1: ", "lemano state pull web-07 --all"} {
		if !strings.Contains(head, want) {
			t.Errorf("head lacks %q:\n%s", want, head)
		}
	}
	for _, l := range d.Head {
		if len(l) > headWidth {
			t.Errorf("head line of %d columns: %q", len(l), l)
		}
	}
}

// A bind mount of a container is declared by the container engine: it is
// no resource, and the head counts it with the rule.
func TestDeclarationLeavesOutContainerMounts(t *testing.T) {
	h := newBuiltinHarness(t)
	h.host("web-07", inventory(
		pkg("nginx", [2]string{"manual", "true"}),
		testutil.Object{Kind: "ContainerMount", ID: "web/etc/nginx", Fields: [][2]string{
			{"engine", "docker"}, {"container", "web"}, {"source", "/srv/nginx"}, {"destination", "/etc/nginx"},
		}},
	))
	h.discoverFull(t, target("web-07", nil))
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07"})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resources(d) {
		if r.Kind == "ContainerMount" {
			t.Errorf("a container mount is declared: %+v", r)
		}
	}
	head := strings.Join(d.Head, "\n")
	for _, want := range []string{"Declaration of the 1 of the 2 objects", "ContainerMount 1: declared by the container engine, not on the host"} {
		if !strings.Contains(head, want) {
			t.Errorf("head lacks %q:\n%s", want, head)
		}
	}
	// The state still lists it: only the declaration leaves it out.
	if l := readableObjects(t, h, "ContainerMount"); len(l.Items) != 1 {
		t.Errorf("state lists %d container mounts, want 1", len(l.Items))
	}
}

// Every resource's spec is valid against its kind's schema, and what a
// document gives for a field survives JSON.
func TestDeclarationSpecsAreValid(t *testing.T) {
	h := declarationHarness(t)
	d, err := h.eng.Declaration(t.Context(), v1alpha1.DeclarationRequest{Name: "web-07", Files: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range resources(d) {
		k, ok := h.eng.kinds.Get(r.Kind)
		if !ok {
			t.Fatalf("unknown kind %s", r.Kind)
		}
		b, err := json.Marshal(r.Spec)
		if err != nil {
			t.Fatal(err)
		}
		var round map[string]any
		if err := json.Unmarshal(b, &round); err != nil {
			t.Fatal(err)
		}
		if err := k.ValidateSpec(round); err != nil {
			t.Errorf("%s %s: %v", r.Kind, r.Name, err)
		}
	}
}

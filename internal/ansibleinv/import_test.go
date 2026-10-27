// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/internal/targets"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var (
	day1 = time.Date(2026, 10, 27, 9, 0, 0, 0, time.UTC)
	day2 = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)
)

// fixtureJSON returns the fixture decoded, for a test to change.
func fixtureJSON(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(listJSON(t), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func hostvars(m map[string]any) map[string]any {
	return m["_meta"].(map[string]any)["hostvars"].(map[string]any)
}

// writeJSON saves m in a new directory and returns the path.
func writeJSON(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "inventory.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func importOptions(t *testing.T, out, from string, now time.Time) ImportOptions {
	t.Helper()
	return ImportOptions{FromJSON: from, Out: out, Options: testOptions, Now: now}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // G304: a test reads the files it wrote
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestImportFromJSON(t *testing.T) {
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	rep, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day1))
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Written || rep.Hosts != 9 || !slices.Equal(rep.Added, []string{"app-01", "bare-01", "db-01", "odd-name.example", "old-01", "web-01", "web-02"}) {
		t.Errorf("report = %+v", rep)
	}
	if len(rep.Skipped) != 2 || len(rep.BadGroups) != 1 || len(rep.Renamed) != 1 {
		t.Errorf("skipped = %+v, bad groups = %+v", rep.Skipped, rep.BadGroups)
	}
	got := readFile(t, out)

	golden := "testdata/imported.yaml"
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if want := readFile(t, golden); got != want {
		t.Errorf("the generated file differs from %s (run with -update to rewrite it):\n%s", golden, got)
	}

	// The file loads as target files do, with everything the import maps.
	loaded, err := targets.Load(context.Background(), out)
	if err != nil {
		t.Fatalf("the generated file does not load: %v", err)
	}
	byName := map[string]targets.Target{}
	for _, tg := range loaded {
		byName[tg.Name] = tg
	}
	web := byName["web-01"]
	c := web.Connector
	if c.Host != "10.0.1.11" || c.Port != 2222 || c.User != "deploy" || c.Credential != "file:/home/op/.ssh/web_key" ||
		c.ProxyCommand != "ssh -W %h:%p -q jump@bastion.example.com" {
		t.Errorf("web-01 connector = %+v", c)
	}
	for _, l := range []string{"ansible.lemano.web", "ansible.lemano.internal", "ansible.lemano.eu-west.1"} {
		if web.Labels[l] != "true" {
			t.Errorf("web-01 labels = %v, want %s", web.Labels, l)
		}
	}
	if len(web.Labels) != 3 {
		t.Errorf("web-01 labels = %v", web.Labels)
	}
	if byName["app-01"].Connector.ProxyJump != "ops@jump.example.com:2200" {
		t.Errorf("app-01 = %+v", byName["app-01"].Connector)
	}
	if byName["db-01"].Connector.Privilege != targets.PrivilegeUser {
		t.Errorf("db-01 privilege = %q", byName["db-01"].Connector.Privilege)
	}
	selector, err := targets.ParseSelector("ansible.lemano.web=true")
	if err != nil {
		t.Fatal(err)
	}
	var selected []string
	for _, tg := range loaded {
		if selector.Matches(tg.Labels) {
			selected = append(selected, tg.Name)
		}
	}
	if !slices.Equal(selected, []string{"web-01", "web-02"}) {
		t.Errorf("-l ansible.lemano.web=true selects %v", selected)
	}

	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(out))
	if len(entries) != 1 {
		t.Errorf("the directory holds %d entries, want only the file", len(entries))
	}
}

func TestImportPasswordsNeverReachAFileAReportOrAnError(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "hosts.yaml")
	rep, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day1))
	if err != nil {
		t.Fatal(err)
	}
	reportJSON, _ := json.Marshal(rep)

	// Errors on the way too: a conflict, a refused file, an unreadable one.
	var errs []string
	hand := filepath.Join(dir, "hand.yaml")
	if err := os.WriteFile(hand, []byte("apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: web-01\nspec:\n  connector:\n    type: ssh\n    host: h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Import(context.Background(), importOptions(t, filepath.Join(dir, "x.yaml"), "testdata/list.json", day1))
	if err == nil {
		t.Fatal("an import that must fail succeeded")
	}
	errs = append(errs, err.Error())
	_, err = Import(context.Background(), importOptions(t, hand, "testdata/list.json", day1))
	if err == nil {
		t.Fatal("an import that must fail succeeded")
	}
	errs = append(errs, err.Error())
	_, err = Import(context.Background(), importOptions(t, out, "testdata/hosts.ini", day1))
	if err == nil {
		t.Fatal("an import that must fail succeeded")
	}
	errs = append(errs, err.Error())

	entries, _ := os.ReadDir(dir)
	var files []string
	for _, e := range entries {
		if !e.IsDir() {
			files = append(files, readFile(t, filepath.Join(dir, e.Name())))
		}
	}
	everything := string(reportJSON) + strings.Join(errs, "\n") + strings.Join(files, "\n")
	for _, secret := range []string{"dummy-not-a-secret", "hunter2"} {
		if strings.Contains(everything, secret) {
			t.Errorf("%q reached a file, the report or an error", secret)
		}
	}
	for _, name := range []string{"ansible_ssh_pass", "ansible_become_password"} {
		if !strings.Contains(string(reportJSON), name) {
			t.Errorf("the report does not name %s", name)
		}
	}
}

func TestReimportAddsUpdatesAndReportsRemoved(t *testing.T) {
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	if _, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day1)); err != nil {
		t.Fatal(err)
	}
	first := readFile(t, out)

	// bare-01 is gone, db-01 has a new port, new-01 is new.
	m := fixtureJSON(t)
	delete(hostvars(m), "bare-01")
	m["ungrouped"] = map[string]any{"hosts": []any{}}
	hostvars(m)["db-01"].(map[string]any)["ansible_port"] = 2022
	hostvars(m)["new-01"] = map[string]any{"ansible_host": "10.0.5.5"}
	m["web"].(map[string]any)["hosts"] = []any{"web-01", "web-02", "new-01"}
	from := writeJSON(t, m)

	rep, err := Import(context.Background(), importOptions(t, out, from, day2))
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Written || !slices.Equal(rep.Added, []string{"new-01"}) || !slices.Equal(rep.Updated, []string{"db-01"}) ||
		!slices.Equal(rep.Removed, []string{"bare-01"}) || rep.Pruned {
		t.Errorf("report = %+v", rep)
	}
	if !slices.Equal(rep.Unchanged, []string{"app-01", "odd-name.example", "old-01", "web-01", "web-02"}) {
		t.Errorf("unchanged = %v", rep.Unchanged)
	}
	second := readFile(t, out)
	if !strings.Contains(second, "name: bare-01") {
		t.Error("a removed host was dropped without --prune")
	}
	if !strings.Contains(second, "port: 2022") || !strings.Contains(second, "name: new-01") {
		t.Errorf("the changes are not in the file:\n%s", second)
	}
	if !strings.Contains(second, "# Imported: 2026-11-03") || !strings.Contains(first, "# Imported: 2026-10-27") {
		t.Error("the header date does not follow the import that wrote the file")
	}

	// With --prune the removed host goes.
	opts := importOptions(t, out, from, day2)
	opts.Prune = true
	rep, err = Import(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Written || !rep.Pruned || !slices.Equal(rep.Removed, []string{"bare-01"}) || len(rep.Added)+len(rep.Updated) != 0 {
		t.Errorf("prune report = %+v", rep)
	}
	if third := readFile(t, out); strings.Contains(third, "bare-01") {
		t.Errorf("--prune kept the removed host:\n%s", third)
	}
	loaded, err := targets.Load(context.Background(), out)
	if err != nil || len(loaded) != 7 {
		t.Errorf("after the prune the file loads %d targets, err %v", len(loaded), err)
	}
}

func TestReimportOfTheSameInventoryWritesNothing(t *testing.T) {
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	if _, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day1)); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, out)
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(out, old, old); err != nil {
		t.Fatal(err)
	}

	rep, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day2))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Written || len(rep.Added)+len(rep.Updated)+len(rep.Removed) != 0 || len(rep.Unchanged) != 7 {
		t.Errorf("report = %+v", rep)
	}
	info, _ := os.Stat(out)
	if readFile(t, out) != before || !info.ModTime().Equal(old) {
		t.Error("the file was rewritten although nothing changed")
	}
}

func TestImportNeverTouchesAFileItDidNotGenerate(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"hand.yaml":   "# my targets\napiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: mine\nspec:\n  connector:\n    type: ssh\n    host: h\n",
		"empty.yaml":  "",
		"edited.yaml": "# " + strings.TrimPrefix(targets.GeneratedMarker, "# ") + " (edited)\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Import(context.Background(), importOptions(t, path, "testdata/list.json", day1))
		if !errors.Is(err, ErrNotGenerated) || !strings.Contains(err.Error(), "--out") {
			t.Errorf("%s: error = %v", name, err)
		}
		if got := readFile(t, path); got != content {
			t.Errorf("%s was changed to %q", name, got)
		}
	}
	// A directory is not a file either.
	if _, err := Import(context.Background(), importOptions(t, dir, "testdata/list.json", day1)); err == nil {
		t.Error("a directory was accepted as the output")
	}
}

func TestImportNameConflictWritesNothing(t *testing.T) {
	dir := t.TempDir()
	hand := filepath.Join(dir, "sub", "web.yaml")
	if err := os.MkdirAll(filepath.Dir(hand), 0o750); err != nil {
		t.Fatal(err)
	}
	doc := "apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: web-02\nspec:\n  connector:\n    type: ssh\n    host: h\n"
	if err := os.WriteFile(hand, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "hosts.yaml")
	_, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day1))
	var ce *ConflictError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v, want a ConflictError", err)
	}
	if len(ce.Conflicts) != 1 || ce.Conflicts[0].Name != "web-02" || ce.Conflicts[0].File != hand || ce.Conflicts[0].Line != 1 {
		t.Errorf("conflicts = %+v", ce.Conflicts)
	}
	if !strings.Contains(err.Error(), "web-02") || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("message = %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a file was written despite the conflict")
	}
	if got := readFile(t, hand); got != doc {
		t.Error("the hand-written file was changed")
	}
}

func TestImportCreatesTheDirectory(t *testing.T) {
	out := filepath.Join(t.TempDir(), "new", "sub", "hosts.yaml")
	rep, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day1))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Unchecked) != 0 || !rep.Written {
		t.Errorf("report = %+v", rep)
	}
	if _, err := targets.Load(context.Background(), out); err != nil {
		t.Error(err)
	}
}

func TestImportDoesNotConflictWithItself(t *testing.T) {
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	for range 2 {
		if _, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day1)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestImportReportsFilesItCouldNotCheck(t *testing.T) {
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.yaml")
	if err := os.WriteFile(broken, []byte("apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata: {name: x}\nspec: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "kustomization.yaml")
	if err := os.WriteFile(other, []byte("apiVersion: kustomize.config.k8s.io/v1beta1\nkind: Kustomization\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := Import(context.Background(), importOptions(t, filepath.Join(dir, "hosts.yaml"), "testdata/list.json", day1))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Unchecked) != 1 || !strings.Contains(rep.Unchecked[0], "broken.yaml") {
		t.Errorf("unchecked = %v", rep.Unchecked)
	}
}

func TestImportWithNothingToImport(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "hosts.yaml")

	empty := writeJSON(t, map[string]any{
		"_meta": map[string]any{"hostvars": map[string]any{}},
		"all":   map[string]any{"children": []any{"ungrouped"}},
	})
	if _, err := Import(context.Background(), importOptions(t, out, empty, day1)); !errors.Is(err, ErrNoHosts) {
		t.Errorf("an empty inventory gave %v", err)
	}

	win := writeJSON(t, map[string]any{
		"_meta":     map[string]any{"hostvars": map[string]any{"w": map[string]any{"ansible_connection": "winrm"}}},
		"all":       map[string]any{"children": []any{"ungrouped"}},
		"ungrouped": map[string]any{"hosts": []any{"w"}},
	})
	if _, err := Import(context.Background(), importOptions(t, out, win, day1)); !errors.Is(err, ErrNothingImportable) ||
		!strings.Contains(err.Error(), "\n  w: ansible_connection is winrm, not SSH") {
		t.Errorf("an inventory of Windows hosts gave %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a file was written for an empty import")
	}
}

func TestImportRefusesBrokenGeneratedFile(t *testing.T) {
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	broken := targets.GeneratedMarker + "\n---\napiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: a\nspec: {}\n"
	if err := os.WriteFile(out, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Import(context.Background(), importOptions(t, out, "testdata/list.json", day1))
	if err == nil || !strings.Contains(err.Error(), "does not read as one target") {
		t.Errorf("error = %v", err)
	}
	if readFile(t, out) != broken {
		t.Error("the file was changed")
	}
}

func TestImportRefusesMoreHostsThanOneFileHolds(t *testing.T) {
	m := fixtureJSON(t)
	hosts := []any{}
	for i := range targets.MaxDocuments + 1 {
		hosts = append(hosts, fmt.Sprintf("bulk-%d", i))
	}
	m["bulk"] = map[string]any{"hosts": hosts}
	_, err := Import(context.Background(), importOptions(t, filepath.Join(t.TempDir(), "h.yaml"), writeJSON(t, m), day1))
	if !errors.Is(err, ErrTooLarge) {
		t.Errorf("error = %v", err)
	}
}

func TestImportFromJSONErrors(t *testing.T) {
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	_, err := Import(context.Background(), importOptions(t, out, filepath.Join(t.TempDir(), "missing.json"), day1))
	if err == nil || !strings.Contains(err.Error(), "missing.json") {
		t.Errorf("error = %v", err)
	}
}

func TestImportRunsAnsibleAndEvaluatesTheHosts(t *testing.T) {
	fakeRich(t)
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	rep, err := Import(context.Background(), ImportOptions{
		Query: Query{Inventories: []string{"rich"}}, Out: out, Options: testOptions, Now: day1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Source != "ansible-inventory --list --inventory=rich" || len(rep.Added) != 15 || len(rep.Skipped) != 4 ||
		len(rep.Renamed) != 4 || len(rep.BadGroups) != 1 || !rep.Written {
		t.Errorf("report = %+v", rep)
	}
	// What the real binary printed for this inventory, with real Ansible.
	golden, err := os.ReadFile(fixturePath(t, "rich/imported.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	// The password reference names the inventory as the file reaches it.
	want := strings.ReplaceAll(string(golden), "/work/rich", referenceSource("rich", "/work", filepath.Dir(out)))
	if got := readFile(t, out); got != want {
		t.Errorf("the file differs from testdata/rich/imported.yaml:\n%s", got)
	}
	if !strings.Contains(readFile(t, out), "password: ansible://p-01?inventory=../") {
		t.Errorf("the inventory is not written relative to the file:\n%s", readFile(t, out))
	}
	if _, err := targets.Load(context.Background(), out); err != nil {
		t.Errorf("the file does not load: %v", err)
	}
}

func TestImportAppliesWhatAnsibleConfigurationSets(t *testing.T) {
	dir := fakeAnsible(t, "cat "+fixturePath(t, "cfg/list.json"))
	fakeAdHoc(t, dir, "cat "+fixturePath(t, "cfg/evaluate.txt"))
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	rep, err := Import(context.Background(), ImportOptions{
		Query: Query{Inventories: []string{"inv"}}, Out: out, Options: testOptions, Now: day1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Added) != 4 || len(rep.Skipped) != 0 {
		t.Errorf("report = %+v", rep)
	}
	// What the real binary wrote with real Ansible and the ansible.cfg in
	// testdata/cfg: the user, the key, the port and the jump host are the
	// configuration's for the hosts that do not set them.
	golden, err := os.ReadFile(fixturePath(t, "cfg/imported.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, out); got != string(golden) {
		t.Errorf("the file differs from testdata/cfg/imported.yaml:\n%s", got)
	}
}

func TestImportPreviewWritesNothing(t *testing.T) {
	fakeRich(t)
	golden, err := os.ReadFile(fixturePath(t, "rich/imported.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	saved := fixturePath(t, "list.json")
	dir := t.TempDir()
	t.Chdir(dir)
	// A file of the operator's with a name the import would write: a preview
	// checks nothing against it, since it is not going to write.
	hand := filepath.Join(dir, "mine.yaml")
	if err := os.WriteFile(hand, []byte("apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: v-01\nspec:\n  connector:\n    type: ssh\n    host: h\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := Import(context.Background(), ImportOptions{Query: Query{Inventories: []string{"rich"}}, Options: testOptions, Now: day1})
	if err != nil {
		t.Fatal(err)
	}
	// A preview has no file to be relative to: the inventory is absolute.
	if rep.Out != "" || rep.Written || rep.Content != string(golden) || len(rep.Added) != 15 {
		t.Errorf("report = %+v", rep)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("a preview left %d files in the directory", len(entries))
	}
	// The same, from a saved file.
	rep, err = Import(context.Background(), ImportOptions{FromJSON: saved, Options: testOptions, Now: day1})
	if err != nil || !strings.HasPrefix(rep.Content, targets.GeneratedMarker+"\n") || rep.Written {
		t.Errorf("preview of a saved file: %+v, %v", rep, err)
	}
	if _, err := Import(context.Background(), ImportOptions{FromJSON: saved, Options: testOptions, Now: day1, Prune: true}); err != nil {
		t.Errorf("prune has nothing to do in a preview, and is no error here: %v", err)
	}
}

// simple makes the output of ansible-inventory --list for hosts without
// groups.
func simple(hosts map[string]map[string]any) map[string]any {
	hv := map[string]any{}
	names := []any{}
	for name, vars := range hosts {
		hv[name] = vars
		names = append(names, name)
	}
	return map[string]any{
		"_meta":     map[string]any{"hostvars": hv},
		"all":       map[string]any{"children": []any{"ungrouped"}},
		"ungrouped": map[string]any{"hosts": names},
	}
}

func TestImportKeepsAHostThatCannotBeImportedThisTime(t *testing.T) {
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	first := writeJSON(t, simple(map[string]map[string]any{
		"web-01": {"ansible_host": "10.0.0.1"}, "web-02": {"ansible_host": "10.0.0.2"}, "gone-01": {}, "winbox": {},
	}))
	if _, err := Import(context.Background(), importOptions(t, out, first, day1)); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, out)

	// web-02 became a template (and is a failure of the saved file), winbox
	// is Windows now, gone-01 is gone.
	second := writeJSON(t, simple(map[string]map[string]any{
		"web-01": {"ansible_host": "10.0.0.1"}, "web-02": {"ansible_host": "{{ x }}"}, "winbox": {"ansible_connection": "winrm"},
	}))
	for _, prune := range []bool{false, true} {
		opts := importOptions(t, out, second, day2)
		opts.Prune = prune
		rep, err := Import(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(rep.Retained, []string{"web-02", "winbox"}) || !slices.Equal(rep.Removed, []string{"gone-01"}) {
			t.Errorf("prune %v: retained %v, removed %v", prune, rep.Retained, rep.Removed)
		}
		var warned []string
		for _, w := range rep.Warnings {
			if strings.HasPrefix(w.Variable, "target ") {
				warned = append(warned, w.Host)
			}
		}
		slices.Sort(warned)
		if !slices.Equal(warned, []string{"web-02", "winbox"}) {
			t.Errorf("warnings for the kept targets: %v", warned)
		}
		got := readFile(t, out)
		for _, name := range []string{"web-02", "winbox"} {
			if !strings.Contains(got, "name: "+name+"\n") {
				t.Errorf("prune %v: %s was dropped:\n%s", prune, name, got)
			}
		}
		if strings.Contains(got, "name: gone-01\n") != !prune {
			t.Errorf("prune %v: gone-01 in the file: %v", prune, !prune)
		}
	}
	// Kept as it was written: web-02's document is the first import's.
	if !strings.Contains(readFile(t, out), "name: web-02\nspec:\n  connector:\n    type: ssh\n    host: 10.0.0.2\n") || !strings.Contains(before, "host: 10.0.0.2") {
		t.Error("the kept target of web-02 changed")
	}
}

func TestImportNamesAreStableAcrossImports(t *testing.T) {
	out := filepath.Join(t.TempDir(), "hosts.yaml")
	one := writeJSON(t, simple(map[string]map[string]any{"web-01": {"ansible_host": "10.0.0.1"}, "web_01": {"ansible_host": "10.0.0.2"}}))
	if _, err := Import(context.Background(), importOptions(t, out, one, day1)); err != nil {
		t.Fatal(err)
	}
	loaded, err := targets.Load(context.Background(), out)
	if err != nil {
		t.Fatal(err)
	}
	byHost := map[string]targets.Target{}
	for _, tg := range loaded {
		byHost[tg.Connector.Host] = tg
	}
	if byHost["10.0.0.1"].Name != "web-01" || byHost["10.0.0.2"].Name != "web-01-1bcc" || byHost["10.0.0.2"].Labels[targets.ImportedHostLabel] != "web_01" {
		t.Errorf("targets = %+v", loaded)
	}
	// The renamed host is selected by its inventory name, as any label.
	sel, err := targets.ParseSelector(targets.ImportedHostLabel + "=web_01")
	if err != nil || !sel.Matches(byHost["10.0.0.2"].Labels) || sel.Matches(byHost["10.0.0.1"].Labels) {
		t.Errorf("selector: %v", err)
	}

	// Another host maps onto the same name: web_01 keeps its name, and so
	// does web-01; the new one gets its own suffix.
	two := writeJSON(t, simple(map[string]map[string]any{
		"web-01": {"ansible_host": "10.0.0.1"}, "web_01": {"ansible_host": "10.0.0.2"}, "WEB-01": {"ansible_host": "10.0.0.3"},
	}))
	rep, err := Import(context.Background(), importOptions(t, out, two, day2))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.Added, []string{"web-01-859d"}) || !slices.Equal(rep.Unchanged, []string{"web-01", "web-01-1bcc"}) || len(rep.Updated) != 0 {
		t.Errorf("added %v, updated %v, unchanged %v", rep.Added, rep.Updated, rep.Unchanged)
	}
	if len(rep.Renamed) != 2 {
		t.Errorf("renamed = %+v", rep.Renamed)
	}
}

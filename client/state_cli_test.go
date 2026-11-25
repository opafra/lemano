// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package client_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/cli"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/testutil"
)

// TestStateCommands runs state list, show and pull against the real
// engine: an object that changed since the baseline is marked, and the
// whole state can be written to a private file.
func TestStateCommands(t *testing.T) {
	w := newWorld(t)
	facts := testutil.DebianFacts("web-07")
	pass := func(live string) fake.Response {
		return fake.Response{Stdout: testutil.Stream{Facts: facts, Objects: []testutil.Object{
			{Kind: "Sysctl", ID: "vm.swappiness", Fields: [][2]string{{"live", live}}},
			{Kind: "Sysctl", ID: "vm.max_map_count", Fields: [][2]string{{"live", "65530"}}},
		}}.Bytes()}
	}
	w.addTarget("web-07", pass("60"), pass("10"))
	w.must(cli.ExitOK, "init")
	w.must(cli.ExitOK, "discover", "-f", w.targets)
	w.must(cli.ExitOK, "baseline", "web-07")
	w.must(cli.ExitOK, "discover", "-f", w.targets)

	stdout, _ := w.must(cli.ExitOK, "state", "list", "web-07")
	contains(t, "state list", stdout, "KIND", "Sysctl", "vm.swappiness", "listed 1 of 2 objects; 1 counted (--all lists them)", "no file under /etc")
	if strings.Contains(stdout, "vm.max_map_count") {
		t.Errorf("state list names a parameter no file sets and nothing changed:\n%s", stdout)
	}
	stdout, _ = w.must(cli.ExitOK, "state", "list", "web-07", "--all")
	contains(t, "state list --all", stdout, "vm.swappiness", "vm.max_map_count")
	if strings.Contains(stdout, "counted") {
		t.Errorf("state list --all counts objects:\n%s", stdout)
	}

	stdout, _ = w.must(cli.ExitOK, "state", "show", "web-07", "Sysctl/vm.swappiness")
	contains(t, "state show", stdout,
		"# Sysctl/vm.swappiness: generation 1 of web-07\n",
		"# baseline (generation 0): changed\n",
		"~ Sysctl \"vm.swappiness\" {\n",
		"~     live = \"10\"\n")
	stdout, _ = w.must(cli.ExitOK, "state", "show", "web-07", "Sysctl/vm.max_map_count", "-g", "0")
	contains(t, "state show of an unchanged object", stdout, "# baseline (generation 0): in sync\n", "  Sysctl \"vm.max_map_count\" {\n")
	stdout, _ = w.must(cli.ExitOK, "state", "show", "web-07", "Sysctl/vm.swappiness", "-o", "json")
	contains(t, "state show -o json", stdout, `"kind": "Sysctl"`, `"live": "10"`, `"target": "web-07"`)

	_, stderr := w.must(cli.ExitUsage, "state", "show", "web-07", "Sysctl/nothing")
	contains(t, "state show of an unknown object", stderr, "lemano state list web-07")

	stdout, _ = w.must(cli.ExitOK, "state", "pull", "web-07")
	contains(t, "state pull", stdout, "# Declaration", "kind: Spec", "lemano.dev/generated-from:", "names: [web-07]",
		"# Declaration of the 1 of the 2 objects read on web-07", "# changed in generation 1, not attributed\n",
		"- kind: Sysctl\n", "- name: vm.swappiness\n", "spec:\n", "value: \"10\"\n", "persist: false\n")
	if strings.Contains(stdout, "vm.max_map_count") {
		t.Errorf("state pull declares a parameter no file sets and nothing changed:\n%s", stdout)
	}
	stdout, _ = w.must(cli.ExitOK, "state", "pull", "web-07", "--all")
	contains(t, "state pull --all", stdout, "formatVersion: ", "kind: StateList", "target: web-07", "generation: 1", "hostname: web-07", "id: vm.swappiness", "live: \"10\"", "conditions: []")
	stdout, _ = w.must(cli.ExitOK, "state", "pull", "web-07", "-o", "json")
	contains(t, "state pull -o json", stdout, `"kind": "Spec"`, `"value": "10"`)
	stdout, _ = w.must(cli.ExitOK, "state", "pull", "web-07", "-g", "0", "-o", "json", "--all")
	contains(t, "state pull -o json --all", stdout, `"generation": 0`, `"live": "60"`, `"live": "65530"`)
	if strings.Contains(stdout, `"summary"`) {
		t.Errorf("state pull --all has a summary:\n%s", stdout)
	}

	out := filepath.Join(w.home, "web-07.yaml")
	stdout, stderr = w.must(cli.ExitOK, "state", "pull", "web-07", "--out", out)
	if stdout != "" || stderr != "" {
		t.Errorf("state pull --out printed %q and %q", stdout, stderr)
	}
	b, err := os.ReadFile(out) //nolint:gosec // a file in the test's own home folder
	if err != nil || !strings.Contains(string(b), "kind: Spec") {
		t.Errorf("file = %q, %v", b, err)
	}
	dir := filepath.Join(w.home, "declarations")
	stdout, stderr = w.must(cli.ExitOK, "state", "pull", "web-07", "--out-dir", dir)
	if stdout != "" || stderr != "" {
		t.Errorf("state pull --out-dir printed %q and %q", stdout, stderr)
	}
	b, err = os.ReadFile(filepath.Join(dir, "web-07.yaml")) //nolint:gosec // a file in the test's own home folder
	if err != nil || !strings.Contains(string(b), "kind: Spec") {
		t.Errorf("document = %q, %v", b, err)
	}
	w.must(cli.ExitUsage, "state", "pull", "web-07", "--out", out, "--out-dir", dir)
	if info, err := os.Stat(out); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, %v; want 0600", info.Mode(), err)
	}
}

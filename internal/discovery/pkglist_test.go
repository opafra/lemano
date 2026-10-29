// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestLongPackageCheckList: the fast check's list reaches the File step on
// its standard input, never in the environment or an argument, which the
// kernel bounds at each exec (128 KiB per string on Linux). With more than
// 200 KB of paths the step still reads them all, and the commands it runs
// still start.
func TestLongPackageCheckList(t *testing.T) {
	var paths []string
	size := 0
	for i := 0; size < 250<<10; i++ {
		p := fmt.Sprintf("/usr/lib/modules/6.1.0-e2e/kernel/drivers/net/ethernet/vendor/driver-%06d.ko", i)
		paths = append(paths, p)
		size += len(p) + 1
	}
	// The step counts what it read, then runs external commands: with
	// the list in the environment, every exec would fail.
	step := `n=$(awk 'NF' | wc -l)
env | wc -c >/dev/null
lemano_emit_error File count "$n"`
	script, err := InventoryScript(InventoryOptions{
		PassID: testPass, Helpers: builtinKinds(t).Helpers(),
		Steps:        []Step{{Kind: ContentKind, Script: step}},
		PackageCheck: "fast", PackageCheckPaths: paths,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(script), "export LEMANO_PACKAGE_CHECK_PATHS") {
		t.Fatal("the list is exported")
	}
	for _, sh := range findShells(t) {
		out := string(runScript(t, sh, script))
		b64 := base64.StdEncoding.EncodeToString
		want := "E\tFile\t" + b64([]byte("count")) + "\t" + b64([]byte(strconv.Itoa(len(paths))))
		if !strings.Contains(out, want) {
			t.Errorf("%s: the step did not read the %d paths (%d bytes); output:\n%.2000s", sh, len(paths), size, out)
		}
		if strings.Contains(out, "\tFile\t\t") {
			t.Errorf("%s: the step failed:\n%.2000s", sh, out)
		}
	}
}

// TestFullCheckBudget: a pass that runs the full check gives the File
// step the check's own budget on top of the step's limit, for that step
// only; a fast pass does not.
func TestFullCheckBudget(t *testing.T) {
	set := builtinKinds(t)
	steps := []Step{{Kind: "Sysctl", Script: "true"}, {Kind: ContentKind, Script: "true"}}
	for _, c := range []struct {
		check string
		want  bool
	}{{"full", true}, {"", true}, {"fast", false}, {"off", false}} {
		script, err := InventoryScript(InventoryOptions{
			PassID: testPass, Helpers: set.Helpers(), Steps: steps,
			PackageCheck: c.check, PackageCheckTimeout: 5 * time.Minute,
		})
		if err != nil {
			t.Fatal(err)
		}
		s := string(script)
		got := strings.Contains(s, "(\nLEMANO_PACKAGE_CHECK_TIME=300\nLEMANO_COMMAND_TIMEOUT=$((LEMANO_COMMAND_TIMEOUT + LEMANO_PACKAGE_CHECK_TIME))")
		if got != c.want {
			t.Errorf("check %q: budget in the script = %v, want %v", c.check, got, c.want)
		}
		if strings.Count(s, "LEMANO_PACKAGE_CHECK_TIME=") > 1 || strings.Contains(s, "lemano_run Sysctl 'true'\n)") {
			t.Errorf("check %q: the budget reaches another step:\n%s", c.check, s[strings.Index(s, "lemano_header"):])
		}
	}
}

// TestStepArgumentSize: the helper library and a kind's step reach sh -c
// as one argument, which Linux bounds at 128 KiB. Each must stay well
// under it.
func TestStepArgumentSize(t *testing.T) {
	set := builtinKinds(t)
	const limit = 96 << 10
	largest, name := 0, ""
	for _, k := range set.All() {
		n := len("set -eu\n") + len(set.Helpers()) + 1 + len(k.ReadScript)
		if n > largest {
			largest, name = n, k.Name
		}
		if n > limit {
			t.Errorf("the helper library and the %s step are %d bytes: over %d", k.Name, n, limit)
		}
	}
	for _, s := range []string{factsStep} {
		if n := len(set.Helpers()) + len(s); n > limit {
			t.Errorf("the helper library and the facts step are %d bytes: over %d", n, limit)
		}
	}
	t.Logf("largest: the helper library and the %s step, %d bytes (limit %d, the kernel's 131072)", name, largest, limit)
}

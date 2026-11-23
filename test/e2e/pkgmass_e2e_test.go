// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

// changeCtimes is a script that changes the change time of package files,
// and nothing else: their content, modification time and final mode stay
// as they were, so nothing on the host reacts (a service manager that
// compares unit files' times, a language runtime that recompiles a
// cached file). It takes the files whose paths are longer than $1
// characters, until their paths add up to about 220 KB: after an
// upgrade, as many files change at once, far over what the kernel lets
// one variable of the environment hold (128 KiB). Removing the owner's
// read bit and putting it back does not stop root from reading them.
const changeCtimes = `if command -v dpkg >/dev/null 2>&1; then
	find /var/lib/dpkg/info -maxdepth 1 -name '*.list' -exec cat -- {} +
else
	rpm -qa --qf '[%{FILENAMES}\n]'
fi | sort -u | awk -v min="$1" 'length($0) > min { n += length($0) + 1; print } n > 220000 { exit }' |
	tr '\n' '\0' >/tmp/lemano-e2e-ctime
xargs -0 chmod -f u-r </tmp/lemano-e2e-ctime || :
xargs -0 chmod -f u+r </tmp/lemano-e2e-ctime || :
tr '\0' '\n' </tmp/lemano-e2e-ctime | wc -l
rm -f /tmp/lemano-e2e-ctime`

// untilFast runs passes until one runs the fast check: the first full
// check, which a loaded lab may stop at its time limit, is then done.
func untilFast(t *testing.T, e *env, name string) {
	t.Helper()
	for range 3 {
		if res := e.discover(0, name); res.PackageCheck != nil && res.PackageCheck.Mode == "fast" {
			return
		}
	}
	t.Fatalf("%s: no pass ran the fast check: the full check never ran whole", name)
}

// TestPackageFileMassChange: thousands of package files whose change time
// moved but not their content. Where they are a small share of the
// package files (revert-rocky, long paths only), the next pass checks
// them one by one: its list reaches the File step on standard input, the
// pass succeeds and reports nothing modified. Where they are more than a
// quarter of them (revert-debian, every path), the pass runs the full
// check instead. It runs on the revert hosts, which no shared baseline
// reads, under an exclusive lease.
func TestPackageFileMassChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	for _, c := range []struct {
		host, mode string
		// minLen keeps the paths longer than this.
		minLen string
	}{{hostRevertRocky, "fast", "60"}, {hostRevertDebian, "full", "0"}} {
		t.Run(c.host, func(t *testing.T) {
			t.Parallel()
			leaseExclusive(t, c.host)
			r := newRevertCLI(t, c.host, "", nil)
			e := r.e
			untilFast(t, e, c.host)
			n := strings.TrimSpace(r.h.root("set -- " + c.minLen + "\n" + changeCtimes))
			t.Logf("%s: change times moved on %s package files", c.host, n)
			start := time.Now()
			res := e.discover(0, c.host)
			t.Logf("%s: pass after the mass change (%s check): %s", c.host, c.mode, time.Since(start).Round(10*time.Millisecond))
			if res.PackageCheck == nil || res.PackageCheck.Mode != c.mode {
				t.Fatalf("after the mass change: package check %+v, want %s", res.PackageCheck, c.mode)
			}
			for _, pe := range withoutHostKernel(res.Errors) {
				if pe.Kind == "File" {
					t.Errorf("File error after the mass change: %+v", pe)
				}
			}
			if res.Objects != nil {
				for _, id := range append(res.Objects.Added, res.Objects.Changed...) {
					if strings.HasPrefix(id, "File//usr/") {
						t.Errorf("%s reported after a change of its change time alone", id)
					}
				}
			}
			start = time.Now()
			if again := e.discover(0, c.host); again.PackageCheck == nil || again.PackageCheck.Mode != "fast" {
				t.Errorf("the pass after: package check %+v, want fast", again.PackageCheck)
			}
			t.Logf("%s: the fast pass after it: %s", c.host, time.Since(start).Round(10*time.Millisecond))
		})
	}
}

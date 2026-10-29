// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strings"
	"testing"
	"time"
)

// touchPackageFiles is a script that sets the times of package files with
// long names (so that they stay a small share of the files on hosts with
// many) whose paths add up to about 220 KB, without changing their
// content: after an upgrade, as many files change at once. Their list is
// far over what the kernel lets one variable of the environment hold
// (128 KiB).
const touchPackageFiles = `if command -v dpkg >/dev/null 2>&1; then
	find /var/lib/dpkg/info -maxdepth 1 -name '*.list' -exec cat -- {} +
else
	rpm -qa --qf '[%{FILENAMES}\n]'
fi | sort -u | awk -v min="$1" 'length($0) > min { n += length($0) + 1; print } n > 220000 { exit }' | tr '\n' '\0' | xargs -0 touch -c -h --`

// TestPackageFileMassChange: thousands of package files whose times
// changed but not their content. On rocky-9, where they are a small
// share of the package files, the next pass checks them one by one: its
// list reaches the File step on standard input, the pass succeeds and
// reports nothing modified. On debian-12, where they are more than a
// quarter of the package files, the pass runs the full check instead.
func TestPackageFileMassChange(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	for _, c := range []struct {
		host, mode string
		// minLen keeps paths longer than this: on debian-12 all of
		// them, a large share of its package files.
		minLen string
	}{{"rocky-9", "fast", "60"}, {"debian-12", "full", "0"}} {
		t.Run(c.host, func(t *testing.T) {
			t.Parallel()
			var h labHost
			for _, l := range labHosts(t) {
				if l.name == c.host {
					h = l
				}
			}
			if h.name == "" {
				t.Skipf("no lab host %s", c.host)
			}
			leaseExclusive(t, h.name)
			r := newRemote(t, h)
			e := firstPass(t, h).env(t)
			if res := e.discover(0, h.name); res.PackageCheck == nil || res.PackageCheck.Mode != "fast" {
				t.Fatalf("a pass after the first: package check %+v, want fast", res.PackageCheck)
			}
			r.must(t, "set -- "+c.minLen+"\n"+touchPackageFiles, true)
			start := time.Now()
			res := e.discover(0, h.name)
			t.Logf("%s: pass after the mass change (%s check): %s", h.name, c.mode, time.Since(start).Round(10*time.Millisecond))
			if res.PackageCheck == nil || res.PackageCheck.Mode != c.mode {
				t.Fatalf("after the mass change: package check %+v, want %s", res.PackageCheck, c.mode)
			}
			for _, pe := range res.Errors {
				if pe.Kind == "File" {
					t.Errorf("File error after the mass change: %+v", pe)
				}
			}
			if res.Objects != nil {
				for _, id := range append(res.Objects.Added, res.Objects.Changed...) {
					if strings.HasPrefix(id, "File//usr/") {
						t.Errorf("%s reported after a change of times alone", id)
					}
				}
			}
			start = time.Now()
			if again := e.discover(0, h.name); again.PackageCheck == nil || again.PackageCheck.Mode != "fast" {
				t.Errorf("the pass after: package check %+v, want fast", again.PackageCheck)
			}
			t.Logf("%s: the fast pass after it: %s", h.name, time.Since(start).Round(10*time.Millisecond))
		})
	}
}

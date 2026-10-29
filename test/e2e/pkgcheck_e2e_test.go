// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"testing"
	"time"
)

// TestPackageFileFastCheck: after the first pass, which runs the package
// manager's full check, a pass compares the metadata of the package files
// with the previous pass's and checks only those that differ. A package
// file under /usr edited by hand is caught by the next pass, and so is the
// same edit with its modification time set back, through its change time.
// The full check runs again only on --full-package-check.
func TestPackageFileFastCheck(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	eachRootHost(t, func(t *testing.T, h labHost) {
		const path = "/usr/lib/os-release"
		const id = "File/" + path
		r := newRemote(t, h)
		r.must(t, "cp -p "+path+" /root/lemano-e2e-os-release", true)
		r.restore(t, "if [ -f /root/lemano-e2e-os-release ]; then cat /root/lemano-e2e-os-release > "+path+"; rm -f /root/lemano-e2e-os-release; fi")

		e := firstPass(t, h).env(t)
		start := time.Now()
		full := e.discover(0, h.name, "--full-package-check")
		t.Logf("%s: pass with the full check: %s", h.name, time.Since(start).Round(10*time.Millisecond))
		if full.PackageCheck == nil || full.PackageCheck.Mode != "full" || full.PackageCheck.LastFull == nil {
			t.Fatalf("--full-package-check: package check = %+v, want full", full.PackageCheck)
		}
		start = time.Now()
		fast := e.discover(0, h.name)
		t.Logf("%s: pass with the fast check: %s", h.name, time.Since(start).Round(10*time.Millisecond))
		if fast.PackageCheck == nil || fast.PackageCheck.Mode != "fast" {
			t.Fatalf("a pass within the interval: package check = %+v, want fast", fast.PackageCheck)
		}
		if fast.Generation != nil {
			t.Errorf("a fast pass with nothing changed wrote generation %d", *fast.Generation)
		}

		// An edit by hand: the next fast pass sees the file differ from its
		// package, outside the places the File kind walks.
		r.must(t, "printf '# lemano e2e\\n' >> "+path, true)
		res := e.discover(0, h.name)
		if res.PackageCheck == nil || res.PackageCheck.Mode != "fast" || res.Objects == nil || !slices.Contains(res.Objects.Added, id) {
			t.Fatalf("after an edit: package check %+v, objects %+v; want %s added by a fast pass", res.PackageCheck, res.Objects, id)
		}
		r.must(t, "cat /root/lemano-e2e-os-release > "+path, true)
		if res = e.discover(0, h.name); res.Objects == nil || !slices.Contains(res.Objects.Removed, id) {
			t.Fatalf("after putting it back: objects %+v; want %s removed", res.Objects, id)
		}

		// The same edit with the modification time set back: the change
		// time still moves.
		r.must(t, "m=$(stat -c %y "+path+") && printf '# lemano e2e\\n' >> "+path+" && touch -d \"$m\" "+path, true)
		if res = e.discover(0, h.name); res.Objects == nil || !slices.Contains(res.Objects.Added, id) {
			t.Fatalf("after an edit with its time set back: objects %+v; want %s added", res.Objects, id)
		}
		r.must(t, "cat /root/lemano-e2e-os-release > "+path, true)
		if res = e.discover(0, h.name); res.Objects == nil || !slices.Contains(res.Objects.Removed, id) {
			t.Fatalf("after putting it back: objects %+v; want %s removed", res.Objects, id)
		}
		e.settle(t, h)
	})
}

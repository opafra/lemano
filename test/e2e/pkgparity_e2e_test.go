// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestPackageFastMatchesFull: after the same changes by hand, the fast
// check reports the same package files as the package manager's own check
// (rpm -Va, dpkg --verify), for those paths. The changes: a package file
// under /usr edited, another deleted, and an account added, which
// rewrites /etc/passwd and the files beside it. rpm's setup package turns
// the digest check of those off (%verify(not md5 size mtime)), and dpkg
// owns none of them: neither reports them, so the fast check must not
// either. It runs on the revert hosts under an exclusive lease, and puts
// everything back.
func TestPackageFastMatchesFull(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	const edited, deleted = "/usr/lib/os-release", "/usr/bin/tac"
	accounts := []string{"/etc/passwd", "/etc/group", "/etc/shadow", "/etc/gshadow", "/etc/subuid", "/etc/subgid"}
	watched := append([]string{edited, deleted}, accounts...)
	for _, host := range []string{hostRevertRocky, hostRevertDebian} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			leaseExclusive(t, host)
			r := newRevertCLI(t, host, "", nil)
			e := r.e
			r.h.cleanup("userdel -r lemano-e2e-parity 2>/dev/null; " +
				"[ -f /root/lemano-e2e-os-release ] && cat /root/lemano-e2e-os-release >" + edited + " && rm -f /root/lemano-e2e-os-release; " +
				"[ -f /root/lemano-e2e-tac ] && mv /root/lemano-e2e-tac " + deleted + "; true")
			untilFast(t, e, host)
			r.h.root("cp -p " + edited + " /root/lemano-e2e-os-release && printf '# lemano e2e\\n' >>" + edited +
				" && cp -p " + deleted + " /root/lemano-e2e-tac && rm -f " + deleted +
				" && useradd -m lemano-e2e-parity")
			res := e.discover(0, host)
			if res.PackageCheck == nil || res.PackageCheck.Mode != "fast" {
				t.Fatalf("after the changes: package check %+v, want fast", res.PackageCheck)
			}
			var fast []string
			if res.Objects != nil {
				for _, p := range []string{edited, deleted} {
					if slices.Contains(res.Objects.Added, "File/"+p) || slices.Contains(res.Objects.Changed, "File/"+p) {
						fast = append(fast, p)
					}
				}
			}
			keys := make([]string, 0, len(accounts))
			for _, p := range accounts {
				if strings.TrimSpace(r.h.root("[ -e "+p+" ] && echo yes || true")) == "yes" {
					keys = append(keys, "File/"+p)
				}
			}
			for key, st := range e.records(keys...) {
				if st["packageModified"] == true {
					fast = append(fast, strings.TrimPrefix(key, "File/"))
				}
			}
			out := r.h.root(`if command -v dpkg >/dev/null 2>&1; then dpkg --verify --verify-format rpm; else rpm -Va; fi 2>/dev/null || true`)
			var full []string
			for _, line := range strings.Split(out, "\n") {
				f := strings.Fields(line)
				if len(f) > 0 && slices.Contains(watched, f[len(f)-1]) && !slices.Contains(full, f[len(f)-1]) {
					full = append(full, f[len(f)-1])
				}
			}
			slices.Sort(fast)
			slices.Sort(full)
			t.Logf("%s: fast %v, full %v", host, fast, full)
			if !slices.Equal(fast, full) {
				t.Errorf("%s: the fast check reports %v, the package manager %v", host, fast, full)
			}
			for _, p := range accounts {
				if slices.Contains(fast, p) {
					t.Errorf("%s: %s reported changed after useradd", host, p)
				}
			}
			// The full check, split by package over the processors, sees
			// the watched files as the fast check did: nothing about them
			// changes in its pass.
			full2 := e.discover(0, host, "--full-package-check")
			if full2.PackageCheck == nil || full2.PackageCheck.Mode != "full" {
				t.Fatalf("--full-package-check: package check %+v, want full", full2.PackageCheck)
			}
			if o := full2.Objects; o != nil {
				for _, p := range watched {
					id := "File/" + p
					if slices.Contains(o.Added, id) || slices.Contains(o.Removed, id) || slices.Contains(o.Changed, id) {
						t.Errorf("%s: the full check sees %s otherwise than the fast check: %+v", host, p, o)
					}
				}
			}
			if st := e.records("File/" + edited)["File/"+edited]; st["packageModified"] != true {
				t.Errorf("%s: after the full check, %s: %v; want packageModified", host, edited, st)
			}
		})
	}
}

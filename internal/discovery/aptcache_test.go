// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The apt tools read apt's binary cache as an ordinary account when it is
// current, and run with the cache files turned off when it is not (or when
// that read fails). Whichever way, the counts are the same.
func TestFactsAptCache(t *testing.T) {
	rootIDs := "case \"$*\" in\n'-u') echo 0 ;;\n'-u -- nobody') echo 65534 ;;\n'-g -- nobody') echo 65534 ;;\n*) exit 1 ;;\nesac"
	userIDs := "case \"$*\" in\n'-u') echo 1000 ;;\n*) exit 1 ;;\nesac"
	current := map[string]string{"var/cache/apt/pkgcache.bin": "x", "var/lib/dpkg/status": "", "var/lib/apt/lists/a_Packages": ""}
	currentOld := []string{"var/lib/dpkg/status", "var/lib/apt/lists/a_Packages", "var/lib/apt/lists"}
	stale := []string{"var/cache/apt/pkgcache.bin", "var/lib/apt/lists/a_Packages", "var/lib/apt/lists"}

	tests := []struct {
		name      string
		ids       string
		files     map[string]string
		old       []string
		onlyCache bool // the fake apt-get fails unless the cache files are turned off
		wantRan   []string
	}{
		{"current cache, root: read as nobody", rootIDs, current, currentOld, false, []string{
			"setpriv --reuid=65534 --regid=65534 --init-groups -- apt-get -s -q -o Dir::Log::Planner= upgrade", "apt-get -s -q -o Dir::Log::Planner= upgrade"}},
		{"current cache, not root: read directly", userIDs, current, currentOld, false, []string{
			"apt-get -s -q -o Dir::Log::Planner= upgrade"}},
		{"current cache, root without an account: cache files off", "echo 0", current, currentOld, false, []string{
			"apt-get -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= -s -q -o Dir::Log::Planner= upgrade"}},
		{"stale cache: cache files off", rootIDs, current, stale, false, []string{
			"apt-get -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= -s -q -o Dir::Log::Planner= upgrade"}},
		{"no cache file: cache files off", rootIDs, nil, nil, false, []string{
			"apt-get -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= -s -q -o Dir::Log::Planner= upgrade"}},
		{"the read as nobody fails: run again with cache files off", rootIDs, current, currentOld, true, []string{
			"setpriv --reuid=65534 --regid=65534 --init-groups -- apt-get -s -q -o Dir::Log::Planner= upgrade", "apt-get -s -q -o Dir::Log::Planner= upgrade",
			"apt-get -o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= -s -q -o Dir::Log::Planner= upgrade"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := filepath.Join(t.TempDir(), "log")
			env := debianEnv("6.1.0-28-amd64", "6.1.0-28-amd64")
			env.Tools["id"] = tt.ids
			env.Tools["setpriv"] = `echo "setpriv $*" >> ` + log + `
while [ "$1" != "--" ]; do shift; done
shift
exec "$@"`
			guard := ""
			if tt.onlyCache {
				guard = `case "$*" in *Dir::Cache::pkgcache=*) ;; *) exit 1 ;; esac` + "\n"
			}
			env.Tools["apt-get"] = `echo "apt-get $*" >> ` + log + "\n" + guard + `cat <<'EOF'
Inst perl-base [5.36.0-7] (5.36.0-8 Debian-Security:12/oldstable-security [amd64])
Inst tzdata [2026c] (2026e Debian:12.13/oldstable-updates [all])
EOF`
			env.Files = tt.files
			env.Old = tt.old
			got := runFactsStep(t, env)
			if got.Values[FactUpdatesPending] != "2" || got.Values[FactUpdatesSecurity] != "1" {
				t.Errorf("updates = %q pending, %q security; want 2 and 1", got.Values[FactUpdatesPending], got.Values[FactUpdatesSecurity])
			}
			ran, _ := os.ReadFile(log) //nolint:gosec // written by the fake tools of this test
			lines := strings.Split(strings.TrimSpace(string(ran)), "\n")
			if len(lines) != len(tt.wantRan) {
				t.Fatalf("ran %q, want %q", lines, tt.wantRan)
			}
			for i := range lines {
				if lines[i] != tt.wantRan[i] {
					t.Errorf("run %d = %q, want %q", i, lines[i], tt.wantRan[i])
				}
			}
		})
	}
}

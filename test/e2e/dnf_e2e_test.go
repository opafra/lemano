// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/engine"
)

// records returns the status of each object of the latest generation the
// world's store holds, by "Kind/identity". No command shows an object's
// fields yet, so the test reads the store with the engine's own code and
// the world's key.
func (e *env) records(keys ...string) map[string]map[string]any {
	e.t.Helper()
	st, err := engine.OpenStore(e.t.Context(), e.storePath(), engine.KeyOptions{KeyPath: e.keyPath()})
	if err != nil {
		e.t.Fatalf("open the store: %v", err)
	}
	defer func() { _ = st.Close() }()
	names, err := st.Targets(e.t.Context())
	if err != nil || len(names) != 1 {
		e.t.Fatalf("targets = %v, %v; want one", names, err)
	}
	g, err := st.LatestGeneration(e.t.Context(), names[0].Name)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, key := range keys {
		h, ok := g.Objects[key]
		if !ok {
			e.t.Errorf("generation %d has no %s", g.Seq, key)
			continue
		}
		doc, err := st.Object(e.t.Context(), h)
		if err != nil {
			e.t.Fatal(err)
		}
		var rec struct {
			Status map[string]any `json:"status"`
		}
		if err := json.Unmarshal(doc, &rec); err != nil {
			e.t.Fatal(err)
		}
		out[key] = rec.Status
	}
	return out
}

// TestDnfManual is acceptance item 8 of L1.2: on Rocky, the packages the
// lab's image installed by name are manual, their dependencies are not,
// from dnf's history with its write-ahead log; dnf never runs as root.
// The packages the lab added after the image's build (procps-ng,
// nftables, cronie) are in the last transaction.
func TestDnfManual(t *testing.T) {
	t.Parallel()
	var h labHost
	for _, c := range rootHosts(t) {
		if platforms[c.name].family == "rhel" {
			h = c
		}
	}
	if h.name == "" {
		t.Skip("the lab has no host of the RHEL family with sudo")
	}
	lease(t, h.name)
	e := firstPass(t, h).env(t)
	want := map[string]bool{
		"Package/procps-ng": true, "Package/nftables": true, "Package/cronie": true,
		"Package/openssh-server": true, "Package/sudo": true, "Package/bash": true,
		"Package/cronie-anacron": false, "Package/glibc": false, "Package/openssh": false,
	}
	var keys []string
	for k := range want {
		keys = append(keys, k)
	}
	for key, st := range e.records(keys...) {
		if st["manual"] != want[key] {
			t.Errorf("%s: manual = %v, want %v", key, st["manual"], want[key])
		}
		// The history also names the repository each package came from, and the
		// lab image holds no repository metadata, so no candidate is known.
		// The image's own install is the history's first transaction;
		// the lab's image adds its packages in later ones.
		if sys := key == "Package/bash" || key == "Package/glibc"; st["installedWithSystem"] != sys {
			t.Errorf("%s: installedWithSystem = %v, want %v", key, st["installedWithSystem"], sys)
		}
		u, _ := st["unavailable"].(map[string]any)
		if u["manual"] != nil || u["origin"] != nil || u["installedWithSystem"] != nil || u["candidate"] != "NoDnfCache" {
			t.Errorf("%s: unavailable = %v, want only the candidate, for lack of a dnf cache", key, u)
		}
		if origin, _ := st["origin"].(string); origin == "" || (key == "Package/procps-ng" && origin != "baseos") {
			t.Errorf("%s: origin = %q, want the repository dnf installed it from (baseos for procps-ng)", key, st["origin"])
		}
	}
}

// dnfWrites is what the test compares before and after a pass: the
// modification times of everything dnf run as root would have written.
const dnfWrites = `stat -c '%n %Y' /var/log/dnf.log /var/log/dnf.rpm.log /var/log/dnf.librepo.log /var/log/hawkey.log /var/lib/dnf/history.sqlite /var/lib/dnf/history.sqlite-wal /var/cache/dnf /var/cache/dnf/* 2>&1 | sort`

// TestDnfPendingUpdates is the pending-updates item of the L1.2 follow-up:
// on Rocky the counts come from dnf's cache, run as the login user (the
// account a pass through sudo came from), never as root. The lab
// image holds no repository metadata, so both counts are NoDnfCache, never
// NeedsDnf; and nothing dnf writes as root is touched: the only trace is the
// small folder the account's own dnf keeps in /var/tmp.
func TestDnfPendingUpdates(t *testing.T) {
	t.Parallel()
	var h labHost
	for _, c := range rootHosts(t) {
		if platforms[c.name].family == "rhel" {
			h = c
		}
	}
	if h.name == "" {
		t.Skip("the lab has no host of the RHEL family with sudo")
	}
	// The test compares what dnf wrote on the host before and after its
	// passes, so no other test may use the host meanwhile.
	leaseExclusive(t, h.name)
	// The remote reads the host's files through sudo: the login user may
	// not read all of them.
	r := newRemote(t, h)
	before := r.must(t, dnfWrites, true)
	kbBefore, _ := dnfFolder(t, r, h.conn.User)

	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	for pass := 1; pass <= 2; pass++ {
		res := e.discover(0, h.name, "--accept-new-host-key")
		if res.Volatile == nil {
			t.Fatalf("pass %d shows no volatile facts: %+v", pass, res)
		}
		for _, count := range []string{"pending", "security"} {
			if got := res.Volatile.Facts["updates.unavailable."+count]; got != "NoDnfCache" {
				t.Errorf("pass %d: updates.%s = %v (unavailable: %v), want the reason NoDnfCache", pass, count, res.Volatile.Facts["updates."+count], got)
			}
		}
	}
	if after := r.must(t, dnfWrites, true); after != before {
		t.Errorf("two passes changed what dnf writes as root (-before +after):\n%s\n---\n%s", before, after)
	}
	// The one accepted write: the folder of the login user's own dnf,
	// created by the first pass and reused by every other, so that two
	// passes add at most its creation (about 13 KB) and a few KB of log.
	// The package and fact steps run at the same time and both call dnf,
	// so a host's first pass can create the folder twice.
	kb, folders := dnfFolder(t, r, h.conn.User)
	if folders < 1 || folders > 2 {
		t.Errorf("%d dnf folders of %s under /var/tmp, want one or two reused by every pass", folders, h.conn.User)
	}
	if kb-kbBefore > 40 {
		t.Errorf("two passes grew the dnf folder of %s by %d KB, want its creation and a little log", h.conn.User, kb-kbBefore)
	}
}

// dnfFolder returns the size in KB and the number of the folders the dnf
// of a user keeps under /var/tmp.
func dnfFolder(t *testing.T, r remote, user string) (kb, folders int) {
	t.Helper()
	out := r.must(t, `for d in /var/tmp/dnf-`+user+`-*; do [ -d "$d" ] && du -sk "$d"; done; true`, true)
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			n, err := strconv.Atoi(f[0])
			if err != nil {
				t.Fatalf("du printed %q", line)
			}
			kb += n
			folders++
		}
	}
	return kb, folders
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestFirstDiscover is acceptance item 9 on every lab host: the first
// discover, with --accept-new-host-key, pins the host key and writes
// generation 0 with the facts of the identity pass and the right family.
func TestFirstDiscover(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		e := newEnv(t)
		e.initStore()
		e.addHost(h)

		// Without sudo, what needs root is reported and the pass is
		// partial (TestNoSudoHost).
		code, want := 0, "changed"
		if !h.hasSudo() {
			code, want = 7, "partial"
		}
		res := e.discover(code, h.name, "--accept-new-host-key")
		if res.Result != want || res.Generation == nil || *res.Generation != 0 {
			t.Errorf("first discover: result = %q, generation = %v; want %s, generation 0", res.Result, res.Generation, want)
		}
		if res.HostKey == nil || !res.HostKey.NewlyPinned || !strings.HasPrefix(res.HostKey.Fingerprint, "SHA256:") {
			t.Fatalf("first discover: host key = %+v, want a SHA256 fingerprint, newly pinned", res.HostKey)
		}
		if h.hasSudo() && len(res.Errors) != 0 {
			t.Errorf("first discover: errors = %+v, want none", res.Errors)
		}
		if known := readFile(t, e.knownHostsPath()); !strings.Contains(known, h.conn.Host) {
			t.Errorf("the host key was not pinned in known_hosts; the file reads:\n%s", known)
		}

		tgt := e.target(h.name)
		st := tgt.Status
		if st == nil || st.Facts == nil || st.Facts.OS == nil || st.Facts.Kernel == nil {
			t.Fatalf("get target: status = %+v, want facts with os and kernel", st)
		}
		f := st.Facts
		if f.HostKeySHA256 != res.HostKey.Fingerprint {
			t.Errorf("hostKeySha256 = %q, want the connection's %q", f.HostKeySHA256, res.HostKey.Fingerprint)
		}
		if f.Hostname != h.name {
			t.Errorf("hostname = %q, want %q", f.Hostname, h.name)
		}
		if f.MachineAppID == "" || f.Arch == "" || f.Kernel.Running == "" || f.OS.PrettyName == "" {
			t.Errorf("facts = %+v, want machineAppId, arch, kernel and os.prettyName set", f)
		}
		if f.Family != "debian" && f.Family != "rhel" {
			t.Errorf("family = %q, want debian or rhel", f.Family)
		}
		if st.DerivedLabels["family"] != f.Family {
			t.Errorf("derived label family = %q, want %q", st.DerivedLabels["family"], f.Family)
		}
		// Acceptance item 1 of L1.1, for the kinds built so far: the first
		// pass reads them and get target shows the coverage.
		if st.Coverage == nil || len(st.Coverage.KindsFailed) != 0 || !slices.Contains(st.Coverage.KindsRead, "Sysctl") || st.Coverage.Objects["Sysctl"] == 0 {
			t.Errorf("get target: coverage = %+v, want Sysctl read with objects and nothing failed", st.Coverage)
		}
		if f.CPUs == nil || f.MemoryBytes == nil || f.Virtualization == "" || (h.hasSudo() && (f.SSH == nil || f.SSH.PermitRootLogin == "")) {
			t.Errorf("facts = %+v, want cpus, memoryBytes, virtualization and ssh.permitRootLogin", f)
		}
		if st.LatestGeneration == nil || st.LatestGeneration.Seq != 0 || st.TargetUID == "" {
			t.Errorf("latest generation = %+v, targetUid = %q; want generation 0 and a targetUid", st.LatestGeneration, st.TargetUID)
		}
		if want, known := platforms[h.name]; known {
			if f.OS.ID != want.osID || !strings.HasPrefix(f.OS.VersionID, want.versionPrefix) || f.Family != want.family {
				t.Errorf("os.id = %q, os.versionId = %q, family = %q; want %s %s*, family %s",
					f.OS.ID, f.OS.VersionID, f.Family, want.osID, want.versionPrefix, want.family)
			}
			wantPrivilege := "root"
			if !want.root {
				wantPrivilege = "user"
			}
			if res.Privilege != wantPrivilege {
				t.Errorf("privilege = %q, want %q", res.Privilege, wantPrivilege)
			}
		}

		// The same facts, seen through the other commands.
		list := decode[targetList](t, e.expect(0, "get", "targets", "-o", "json"))
		if len(list.Items) != 1 || list.Items[0].Metadata.Name != h.name {
			t.Errorf("get targets: items = %+v, want only %s", list.Items, h.name)
		}
		if table := e.expect(0, "get", "targets"); !strings.Contains(table.Stdout, h.name) || !strings.Contains(table.Stdout, f.Family) {
			t.Errorf("the table of targets should show %s and its family %s:\n%s", h.name, f.Family, table.Stdout)
		}
		hist := e.history(h.name, false)
		if len(hist.Generations) != 1 || hist.Generations[0].Seq != 0 || hist.Generations[0].Trigger != "discover" {
			t.Errorf("history: generations = %+v, want only generation 0, written by discover", hist.Generations)
		}
	})
}

// TestSecondDiscoverWritesNothing is acceptance item 10 on every lab host:
// a second discover with nothing changed writes no generation, and the
// history records the pass as unchanged. The pass identifiers differ, so
// the second pass is a new pass and not the first one read again.
func TestSecondDiscoverWritesNothing(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		e := newEnv(t)
		e.initStore()
		e.addHost(h)
		code, wantFirst, wantSecond := 0, "changed", "unchanged"
		if !h.hasSudo() {
			code, wantFirst, wantSecond = 7, "partial", "partial"
		}
		first := e.discover(code, h.name, "--accept-new-host-key")

		// No flag this time: the pinned key is enough.
		second := e.discover(code, h.name)
		if second.Result != wantSecond || second.Generation != nil || len(second.Changed) != 0 || second.Objects != nil {
			t.Errorf("second discover: result = %q, generation = %v, changed = %v, objects = %+v; want %s, no generation",
				second.Result, second.Generation, second.Changed, second.Objects, wantSecond)
		}
		// Acceptance item 2 of L1.1: an unchanged host sends no content.
		if second.Content != nil {
			t.Errorf("second discover fetched content: %+v", second.Content)
		}
		if second.PassID == "" || second.PassID == first.PassID {
			t.Errorf("second discover: pass id %q, first %q; want a new pass", second.PassID, first.PassID)
		}

		hist := e.history(h.name, true)
		if len(hist.Generations) != 1 {
			t.Errorf("history: %d generations, want 1", len(hist.Generations))
		}
		if len(hist.Passes) != 2 || hist.Passes[0].Result != wantFirst || hist.Passes[1].Result != wantSecond {
			t.Errorf("history --passes: passes = %+v, want a changed pass then an unchanged one", hist.Passes)
		}
		if len(hist.Passes) == 2 {
			t.Logf("%s: first pass %d ms, second pass %d ms", h.name, hist.Passes[0].DurationMs, hist.Passes[1].DurationMs)
		}
		if len(hist.BlindWindows) != 0 {
			t.Errorf("blind windows = %+v, want none: both passes reached the host", hist.BlindWindows)
		}
		// The volatile facts (uptime, boot) vary between passes and must not
		// have counted.
		if hist.Passes[1].Rebooted {
			t.Errorf("the second pass says the host rebooted; a container cannot")
		}
	})
}

// TestHostnameChange is acceptance item 11: a counted fact that changed on
// the host writes generation 1, and diff shows exactly that fact. The test
// changes a host, so it runs on its own, and it puts the name back.
func TestHostnameChange(t *testing.T) {
	h := pickHost(t, true, "debian-13")
	r := newRemote(t, h)
	original := r.read(t, "/proc/sys/kernel/hostname")
	newName := "e2e-" + randomHex(t, 3)

	e := newEnv(t)
	e.initStore()
	e.addHost(h)
	e.discover(0, h.name, "--accept-new-host-key")

	r.restore(t, "hostname "+original)
	r.must(t, "hostname "+newName, true)

	res := e.discover(0, h.name)
	if res.Result != "changed" || res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("discover after the change: result = %q, generation = %v; want changed, generation 1", res.Result, res.Generation)
	}
	if !slices.Equal(res.Changed, []string{"hostname"}) {
		t.Errorf("changed = %v, want [hostname]", res.Changed)
	}

	d := e.diff(h.name, "0", "1")
	if len(d.Facts) != 1 || d.Facts[0].Name != "hostname" ||
		string(d.Facts[0].Old) != `"`+original+`"` || string(d.Facts[0].New) != `"`+newName+`"` {
		t.Errorf("diff 0 1: facts = %+v, want only hostname %q -> %q", d.Facts, original, newName)
	}
	// The host name is also a kernel parameter.
	if len(d.Objects.Added)+len(d.Objects.Removed) != 0 || !slices.Equal(d.Objects.Changed, []string{"Sysctl/kernel.hostname"}) {
		t.Errorf("diff 0 1: objects = %+v, want only Sysctl/kernel.hostname changed", d.Objects)
	}
	if d.FromTargetUID != d.ToTargetUID {
		t.Errorf("a changed hostname started a new life of the target: %s -> %s", d.FromTargetUID, d.ToTargetUID)
	}

	if human := e.expect(0, "diff", h.name, "0", "1"); !strings.Contains(human.Stdout, newName) || !strings.Contains(human.Stdout, original) {
		t.Errorf("the diff should show both names:\n%s", human.Stdout)
	}
	hist := e.history(h.name, false)
	if len(hist.Generations) != 2 || !slices.Equal(hist.Generations[1].Changed, []string{"hostname"}) {
		t.Errorf("history = %+v, want generations 0 and 1, the second changing hostname", hist.Generations)
	}
	e.expect(0, "verify", h.name)
}

// TestNoSudoHost is acceptance item 15: on the host where lemano has no
// sudo, the pass completes as the login user and says so.
func TestNoSudoHost(t *testing.T) {
	t.Parallel()
	var h labHost
	for _, candidate := range labHosts(t) {
		if !candidate.hasSudo() {
			h = candidate
		}
	}
	if h.name == "" {
		t.Skip("the lab has no host without sudo")
	}
	e := newEnv(t)
	e.initStore()
	e.addHost(h)

	// Acceptance item 9 of L1.1: what needs root is reported as permission
	// denied, the rest is read, and the pass is partial (exit code 7).
	res := e.discover(7, h.name, "--accept-new-host-key")
	if res.Privilege != "user" || res.Result != "partial" || res.Generation == nil {
		t.Errorf("no-sudo host: privilege = %q, result = %q, generation = %v; want user, partial, generation 0", res.Privilege, res.Result, res.Generation)
	}
	denied := false
	for _, pe := range res.Errors {
		if pe.Kind == "fact" && pe.Scope == "ssh.permitRootLogin" && pe.Message == "permission denied" {
			denied = true
		}
	}
	if !denied {
		t.Errorf("errors = %+v, want ssh.permitRootLogin: permission denied", res.Errors)
	}
	if res.Coverage == nil || !slices.Contains(res.Coverage.KindsRead, "Sysctl") || res.Coverage.Objects["Sysctl"] == 0 {
		t.Errorf("coverage = %+v, want Sysctl read without root", res.Coverage)
	}
	hist := e.history(h.name, true)
	if len(hist.Passes) != 1 || hist.Passes[0].Privilege != "user" {
		t.Errorf("history --passes: passes = %+v, want one pass with privilege user", hist.Passes)
	}
}

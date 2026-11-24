// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"slices"
	"strings"
	"testing"
)

// TestFirstDiscover checks that on every lab host the first discover,
// with --accept-new-host-key, pins the host key and writes generation
// 0 with the facts of the identity pass and the right family.
func TestFirstDiscover(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		// The first discovery is the shared one: it ran once for the whole
		// run, and this test reads its result and the world it left.
		// Without sudo, what needs root is reported, and the pass is
		// partial unless the target declares that it runs without root
		// (TestNoSudoHost).
		b := firstPass(t, h)
		e := b.env(t)
		want := "changed"
		if h.partialWithoutSudo() {
			want = "partial"
		}
		res := b.first
		if res.Result != want || res.Generation == nil || *res.Generation != 0 {
			t.Errorf("first discover: result = %q, generation = %v; want %s, generation 0", res.Result, res.Generation, want)
		}
		if res.HostKey == nil || !res.HostKey.NewlyPinned || !strings.HasPrefix(res.HostKey.Fingerprint, "SHA256:") {
			t.Fatalf("first discover: host key = %+v, want a SHA256 fingerprint, newly pinned", res.HostKey)
		}
		if h.hasSudo() && len(withoutHostKernel(res.Errors)) != 0 {
			t.Errorf("first discover: errors = %+v, want none", res.Errors)
		}
		if !h.hasSudo() && !h.partialWithoutSudo() && !onlyExpected(res.Errors) {
			t.Errorf("first discover: errors = %+v, want only expected gaps", res.Errors)
		}
		if known := readFile(t, e.knownHostsPath()); !strings.Contains(known, h.conn.Host) {
			t.Errorf("the host key was not pinned in known_hosts; the file reads:\n%s", known)
		}

		tgt := e.target(h.name)
		st := tgt.Status
		if st == nil || st.Facts == nil || st.Facts.OS == nil || st.Facts.Kernel == nil {
			t.Fatalf("target show: status = %+v, want facts with os and kernel", st)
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
		// The first pass reads them and target show shows the coverage.
		if st.Coverage == nil || len(st.Coverage.KindsFailed) != 0 || !slices.Contains(st.Coverage.KindsRead, "Sysctl") || st.Coverage.Objects["Sysctl"] == 0 {
			t.Errorf("target show: coverage = %+v, want Sysctl read with objects and nothing failed", st.Coverage)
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
		list := decode[targetList](t, e.expect(0, "target", "list", "-o", "json"))
		if len(list.Items) != 1 || list.Items[0].Metadata.Name != h.name {
			t.Errorf("target list: items = %+v, want only %s", list.Items, h.name)
		}
		if table := e.expect(0, "target", "list"); !strings.Contains(table.Stdout, h.name) || !strings.Contains(table.Stdout, f.Family) {
			t.Errorf("the table of targets should show %s and its family %s:\n%s", h.name, f.Family, table.Stdout)
		}
		hist := e.history(h.name, false)
		if len(hist.Generations) != 1 || hist.Generations[0].Seq != 0 || hist.Generations[0].Trigger != "discover" {
			t.Errorf("history: generations = %+v, want only generation 0, written by discover", hist.Generations)
		}
	})
}

// TestSecondDiscoverWritesNothing checks, on every lab host, that a
// second discover with nothing changed writes no generation, and the
// history records the pass as unchanged. The pass identifiers differ,
// so the second pass is a new pass and not the first one read again.
func TestSecondDiscoverWritesNothing(t *testing.T) {
	t.Parallel()
	forEachHost(t, func(t *testing.T, h labHost) {
		b := firstPass(t, h)
		e := b.env(t)
		code, wantFirst, wantSecond := 0, "changed", "unchanged"
		if h.partialWithoutSudo() {
			code, wantFirst, wantSecond = 7, "partial", "partial"
		}
		first := b.first

		// No flag this time: the pinned key is enough.
		second := e.discover(code, h.name)
		if second.Result != wantSecond || second.Generation != nil || len(second.Changed) != 0 || second.Objects != nil {
			t.Errorf("second discover: result = %q, generation = %v, changed = %v, objects = %+v; want %s, no generation",
				second.Result, second.Generation, second.Changed, second.Objects, wantSecond)
		}
		// An unchanged host sends no content.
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
			t.Logf("%s: steps of the first pass (ms): %v; of the second: %v", h.name, hist.Passes[0].StepMs, hist.Passes[1].StepMs)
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

// TestHostnameChange checks that a counted fact that changed on the
// host writes generation 1, and diff shows exactly that fact. The test
// changes a host, so it runs on its own, and it puts the name back.
func TestHostnameChange(t *testing.T) {
	t.Parallel()
	h := pickHost(t, true, "debian-13")
	leaseExclusive(t, h.name)
	r := newRemote(t, h)
	original := r.read(t, "/proc/sys/kernel/hostname")
	newName := "e2e-" + randomHex(t, 3)

	e := firstPass(t, h).env(t)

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

// onlyExpected reports whether errs holds errors and every one of them is
// an expected privilege gap.
func onlyExpected(errs []passError) bool {
	errs = withoutHostKernel(errs)
	for _, pe := range errs {
		if !pe.Expected {
			return false
		}
	}
	return len(errs) > 0
}

// withoutHostKernel drops the hostKernel gaps, which depend on how the lab
// runs, not on the test, and the files never read because they hold
// credentials (the SSH server's host keys), which every host has.
func withoutHostKernel(errs []passError) []passError {
	return slices.DeleteFunc(slices.Clone(errs), func(pe passError) bool { return pe.Reason == "hostKernel" || pe.Reason == "credentials" })
}

// hasRootLoginGap reports whether errs says sshd's settings could not be
// read for lack of privilege, marked expected or not as expected says.
func hasRootLoginGap(errs []passError, expected bool) bool {
	for _, pe := range errs {
		if pe.Kind == "fact" && pe.Scope == "ssh.permitRootLogin" && pe.Message == "permission denied" && pe.Expected == expected {
			return true
		}
	}
	return false
}

// noSudoHost returns the lab host where lemano has no sudo, or skips.
func noSudoHost(t *testing.T) labHost {
	t.Helper()
	for _, h := range labHosts(t) {
		if !h.hasSudo() {
			return h
		}
	}
	t.Skip("the lab has no host without sudo")
	return labHost{}
}

// TestNoSudoHost checks that on the host where lemano has no sudo,
// the pass runs as the login user and says so. The lab declares the
// host with privilege: user, so what needs root is skipped and the
// pass is complete.
func TestNoSudoHost(t *testing.T) {
	t.Parallel()
	h := noSudoHost(t)
	lease(t, h.name)
	if h.privilege != "user" {
		t.Fatalf("the lab's target file for %s declares privilege %q, want user", h.name, h.privilege)
	}
	b := firstPass(t, h)
	e := b.env(t)

	// What needs root is reported as permission denied, marked
	// expected, and the rest is read; exit code 0 (the shared first
	// discovery of the host expects it).
	res := b.first
	if res.Privilege != "user" || res.Result != "changed" || res.Generation == nil {
		t.Errorf("no-sudo host: privilege = %q, result = %q, generation = %v; want user, changed, generation 0", res.Privilege, res.Result, res.Generation)
	}
	if !onlyExpected(res.Errors) || !hasRootLoginGap(res.Errors, true) {
		t.Errorf("errors = %+v, want only expected gaps, ssh.permitRootLogin among them", res.Errors)
	}
	if res.Coverage == nil || !slices.Contains(res.Coverage.KindsRead, "Sysctl") || res.Coverage.Objects["Sysctl"] == 0 || len(res.Coverage.KindsFailed) != 0 {
		t.Errorf("coverage = %+v, want Sysctl read without root and nothing failed", res.Coverage)
	}
	second := e.discover(0, h.name)
	if second.Result != "unchanged" || !onlyExpected(second.Errors) {
		t.Errorf("second pass: result = %q, errors = %+v; want unchanged with expected gaps", second.Result, second.Errors)
	}

	hist := e.history(h.name, true)
	if len(hist.Passes) != 2 || hist.Passes[0].Privilege != "user" || !onlyExpected(hist.Passes[0].Errors) {
		t.Errorf("history --passes: passes = %+v, want two passes with privilege user and expected gaps", hist.Passes)
	}
	if len(hist.Generations) != 1 || hist.Generations[0].Status != "complete" {
		t.Errorf("history: generations = %+v, want generation 0, complete", hist.Generations)
	}
	tgt := e.target(h.name)
	if tgt.Spec.Connector.Privilege != "user" || tgt.Status == nil || tgt.Status.LastPass == nil ||
		tgt.Status.LastPass.Privilege != "user" || !onlyExpected(tgt.Status.LastPass.Errors) {
		t.Errorf("target show: spec privilege %q, status %+v; want user and the last pass's expected gaps", tgt.Spec.Connector.Privilege, tgt.Status)
	}

	// The people's view says the same, without a failure.
	human := e.expect(0, "discover", h.name, "-f", e.targetsDir)
	if !strings.Contains(human.Stdout, "skipped (needs root)") ||
		!strings.Contains(human.Stdout, "skipped (needs root): "+h.name+": fact ssh.permitRootLogin: permission denied") || human.Stderr != "" {
		t.Errorf("discover table:\nstdout:\n%s\nstderr:\n%s", human.Stdout, human.Stderr)
	}
	if out := e.expect(0, "target", "show", h.name).Stdout; !strings.Contains(out, "skipped (needs root): fact ssh.permitRootLogin: permission denied") {
		t.Errorf("target show table:\n%s", out)
	}
	if out := e.expect(0, "history", h.name, "--passes").Stdout; !strings.Contains(out, "fact ssh.permitRootLogin: skipped (needs root)") {
		t.Errorf("history --passes table:\n%s", out)
	}
}

// TestNoSudoHostUndeclared reads the same host through a target file that
// does not declare privilege: user. The target then expects root, sudo is
// refused, and what the pass cannot read makes it partial (exit code 7).
func TestNoSudoHostUndeclared(t *testing.T) {
	t.Parallel()
	h := noSudoHost(t)
	lease(t, h.name)
	e := newEnv(t)
	e.initStore()
	s := specOf(h)
	s.privilege = ""
	e.writeTarget(s)

	res := e.discover(7, h.name, "--accept-new-host-key")
	if res.Privilege != "user" || res.Result != "partial" || res.Generation == nil {
		t.Errorf("undeclared no-sudo host: privilege = %q, result = %q, generation = %v; want user, partial, generation 0", res.Privilege, res.Result, res.Generation)
	}
	if !hasRootLoginGap(res.Errors, false) {
		t.Errorf("errors = %+v, want ssh.permitRootLogin: permission denied, not expected", res.Errors)
	}
	for _, pe := range res.Errors {
		if pe.Expected {
			t.Errorf("error %+v is expected on a target that expects root", pe)
		}
	}
	if tgt := e.target(h.name); tgt.Spec.Connector.Privilege != "root" {
		t.Errorf("spec.connector.privilege = %q, want root by default", tgt.Spec.Connector.Privilege)
	}
}

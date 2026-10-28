// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/connector"
)

// rootOn returns h as the root account reaches it. The lab authorises a key
// of its own for root on the host that runs without sudo (and only there),
// so that a test can change that host: the login lemano uses on it has no
// way to, and the lab key gives no access to root.
func rootOn(t *testing.T, h labHost) labHost {
	t.Helper()
	key := connector.Credential{Kind: connector.CredentialFile, Value: filepath.Join(stateDir(t), "id_ed25519_root")}
	h.conn.User = "root"
	h.conn.Credential = privateKeyCopy(t, key.String())
	return h
}

// TestNoSudoHostHardenedPermissions is acceptance item 9 of L1.1 with
// permissions a unit test run as root cannot see: on the host declared
// privilege: user, a crontab only root may read and a cron directory only
// root may enter are listed as skipped (needs root), the crontab for the
// Cron and the File kind and the directory for the File kind, and the pass
// is still complete (exit code 0). The entries read from the crontab
// before are kept and marked not read, not recorded as removed. Putting
// the permissions back reads them again. The test changes the host as root, so it runs on its own,
// and it restores the modes.
func TestNoSudoHostHardenedPermissions(t *testing.T) {
	slowScenario(t)
	t.Parallel()
	h := noSudoHost(t)
	if h.privilege != "user" {
		t.Skipf("the lab's target file for %s declares privilege %q, not user", h.name, h.privilege)
	}
	leaseExclusive(t, h.name)
	r := newRemote(t, rootOn(t, h))
	modes := strings.Fields(r.must(t, "stat -c %a /etc/crontab /etc/cron.d", false))
	if len(modes) != 2 {
		t.Fatalf("stat of /etc/crontab and /etc/cron.d printed %q, want two modes", modes)
	}
	r.restore(t, "chmod "+modes[0]+" /etc/crontab\nchmod "+modes[1]+" /etc/cron.d")

	b := firstPass(t, h)
	e := b.env(t)
	if b.first.Result != "changed" || !onlyExpected(b.first.Errors) {
		t.Fatalf("the first pass: result = %q, errors = %+v; want changed with only expected gaps", b.first.Result, b.first.Errors)
	}
	cronBefore := b.first.Coverage.Objects["Cron"]
	// Acceptance item 2 of L1.2: the first generation is the baseline.
	if out := e.expect(0, "baseline", h.name); !strings.Contains(out.Stdout, "Baseline of "+h.name+": generation 0 (accepted now") {
		t.Errorf("baseline: stdout = %q", out.Stdout)
	}

	r.must(t, "chmod 600 /etc/crontab\nchmod 700 /etc/cron.d", false)
	res := e.discover(0, h.name)
	if res.Result != "changed" || res.Privilege != "user" {
		t.Errorf("after hardening: result = %q, privilege = %q; want changed, user, and exit code 0", res.Result, res.Privilege)
	}
	if !onlyExpected(res.Errors) {
		t.Errorf("after hardening: errors = %+v, want only expected gaps", res.Errors)
	}
	for _, want := range []struct{ kind, scope string }{
		{"Cron", "/etc/crontab"}, {"Cron", "/etc/cron.d"}, {"File", "/etc/crontab"}, {"File", "/etc/cron.d"},
	} {
		if !hasGap(res.Errors, want.kind, want.scope) {
			t.Errorf("after hardening: errors = %+v, want %s %s: permission denied, expected", res.Errors, want.kind, want.scope)
		}
	}
	// Acceptance item 3 of L1.2: the entries of the crontab that cannot be
	// read any more are kept, marked not read, not recorded as removed.
	if res.Coverage == nil || len(res.Coverage.KindsFailed) != 0 || !slices.Contains(res.Coverage.KindsRead, "Cron") || res.Coverage.Objects["Cron"] != cronBefore {
		t.Errorf("after hardening: coverage = %+v, want Cron read, nothing failed, and the %d Cron objects kept", res.Coverage, cronBefore)
	}
	kept, ok := notRead(res.Coverage.SourcesNotRead, "Cron", "/etc/crontab")
	if !ok || kept.PassID != res.PassID || len(kept.Objects) == 0 {
		t.Errorf("after hardening: sources not read = %+v, want the Cron entries of /etc/crontab, since pass %s", res.Coverage.SourcesNotRead, res.PassID)
	}
	if res.Generation != nil {
		d := e.diff(h.name, "0", strconv.FormatInt(*res.Generation, 10))
		for _, id := range append(d.Objects.Removed, d.Objects.Changed...) {
			if slices.Contains(kept.Objects, id) {
				t.Errorf("diff after hardening lists %s as removed or changed; it was not read", id)
			}
		}
		if _, ok := notRead(d.NotRead, "Cron", "/etc/crontab"); !ok {
			t.Errorf("diff after hardening: notRead = %+v, want Cron /etc/crontab", d.NotRead)
		}
	} else {
		t.Errorf("after hardening: no generation was written, though /etc/crontab could no longer be read")
	}
	human := e.expect(0, "discover", h.name, "-f", e.targetsDir)
	for _, want := range []string{"skipped (needs root): " + h.name + ": Cron /etc/crontab: permission denied", "File /etc/crontab: permission denied"} {
		if !strings.Contains(human.Stdout, want) {
			t.Errorf("the table of the pass does not say %q:\n%s", want, human.Stdout)
		}
	}
	if len(human.Stderr) != 0 {
		t.Errorf("a skipped gap wrote to standard error:\n%s", human.Stderr)
	}
	get := e.expect(0, "get", "target", h.name)
	if want := "Cron /etc/crontab: not read (permission denied) since pass " + res.PassID; !strings.Contains(get.Stdout, want) {
		t.Errorf("get target does not say %q:\n%s", want, get.Stdout)
	}

	// Against the baseline, the crontab's mode changed; its entries,
	// not read, are as they were.
	vsBase := decode[diffOutput](t, e.expect(0, "diff", h.name, "--baseline", "-o", "json"))
	if vsBase.Baseline == nil || vsBase.Baseline.Seq != 0 || vsBase.States["File//etc/crontab"] != "changed" {
		t.Errorf("diff --baseline: baseline %+v, File//etc/crontab %q; want generation 0 and changed", vsBase.Baseline, vsBase.States["File//etc/crontab"])
	}
	for _, id := range kept.Objects {
		if vsBase.States[id] != "inSync" {
			t.Errorf("diff --baseline: %s is %q, want inSync (kept, not read)", id, vsBase.States[id])
		}
	}
	mode := []fieldChange{{Path: "/status/mode", Op: "replace", From: json.RawMessage(`"0644"`), To: json.RawMessage(`"0600"`)}}
	if f := vsBase.Objects.Fields["File//etc/crontab"]; !slices.ContainsFunc(f, func(c fieldChange) bool { return sameFieldChange(c, mode[0]) }) {
		t.Errorf("diff --baseline fields of File//etc/crontab = %+v, want the mode 0644 -> 0600", f)
	}
	// The file could be listed and not read: the fields that describe its
	// content are kept, marked not read, never shown as removed.
	for _, c := range vsBase.Objects.Fields["File//etc/crontab"] {
		if strings.HasPrefix(c.Path, "/status/content") || c.Path == "/status/sha256Mac" || c.Path == "/status/binary" {
			t.Errorf("diff --baseline: File//etc/crontab shows %s %s though its content was not read", c.Op, c.Path)
		}
	}
	if n, ok := notRead(res.Coverage.SourcesNotRead, "File", "/etc/crontab"); !ok || n.Kept != "content" || n.PassID != res.PassID {
		t.Errorf("after hardening: sources not read = %+v, want File /etc/crontab with its content kept, since pass %s", res.Coverage.SourcesNotRead, res.PassID)
	}
	if want := "File /etc/crontab: content not read (permission denied) since pass " + res.PassID; !strings.Contains(get.Stdout, want) {
		t.Errorf("get target does not say %q:\n%s", want, get.Stdout)
	}
	if text := e.expect(0, "diff", h.name, "--baseline"); !strings.Contains(text.Stdout, "  ~ File//etc/crontab (changed)\n") ||
		!strings.Contains(text.Stdout, `~ status.mode: "0644" -> "0600"`) {
		t.Errorf("diff --baseline does not show the crontab's mode:\n%s", text.Stdout)
	}
	if tg := e.target(h.name); tg.Status == nil || tg.Status.Baseline == nil || tg.Status.Baseline.Seq != 0 || tg.Status.Baseline.Changed == 0 {
		t.Errorf("get target: baseline = %+v, want generation 0 with changed objects", tg.Status)
	}

	r.must(t, "chmod "+modes[0]+" /etc/crontab\nchmod "+modes[1]+" /etc/cron.d", false)
	back := e.discover(0, h.name)
	if back.Result != "changed" || back.Coverage == nil || back.Coverage.Objects["Cron"] != cronBefore || hasGap(back.Errors, "Cron", "/etc/crontab") || len(back.Coverage.SourcesNotRead) != 0 {
		t.Errorf("after restoring the modes: result = %q, coverage = %+v, errors = %+v; want the Cron objects read again", back.Result, back.Coverage, back.Errors)
	}
	if again := decode[diffOutput](t, e.expect(0, "diff", h.name, "--baseline", "-o", "json")); again.States["File//etc/crontab"] != "inSync" {
		t.Errorf("diff --baseline after restoring: File//etc/crontab is %q, want inSync", again.States["File//etc/crontab"])
	}
	e.settle(t, h)
}

// TestUfwEnabled is acceptance item 3 of L1.1 for the ufw view of the
// FirewallRule kind, on a host where ufw is installed and off: with a rule
// and ufw enabled, the rule is an object of the ufw view, loaded and
// enabled, besides the rules ufw put into the kernel; disabling ufw takes
// the view away. The test changes the host, and it puts /etc/ufw back and
// takes ufw's chains out of the kernel.
//
// It is the one test that is not parallel. Turning ufw on makes the kernel
// load the modules of its log target, which every container shares, and
// the first time they are loaded they set net.netfilter.nf_log.* in the
// network namespace of every host. A pass on any host would see that, so
// the test runs before any parallel test starts, and the baselines made
// before it are dropped when it ends.
func TestUfwEnabled(t *testing.T) {
	slowScenario(t)
	h := pickHost(t, true, "ubuntu-24-04")
	if h.name != "ubuntu-24-04" {
		t.Skip("ufw is installed on ubuntu-24-04 only")
	}
	var all []string
	for _, l := range labHosts(t) {
		all = append(all, l.name)
	}
	leaseExclusive(t, all...)
	t.Cleanup(forgetBaselines)
	r := newRemote(t, h)
	const saved, tables, sysctls = "/var/tmp/lemano-e2e-ufw.tar", "/var/tmp/lemano-e2e-tables", "/var/tmp/lemano-e2e-sysctl"
	// ufw's files are put back from a copy. Enabling ufw also makes the
	// filter tables of iptables-nft, and disabling it leaves them, with
	// their jumps into chains that are now empty: tables that were not
	// there to start with are deleted. It also sets the kernel parameters
	// of /etc/ufw/sysctl.conf and leaves them set: they are written back.
	r.restore(t, "if [ -f "+saved+" ]; then\n"+
		"ufw --force disable >/dev/null\nrm -rf /etc/ufw\ntar -C /etc -xpf "+saved+"\nrm -f "+saved+"\n"+
		"for t in 'ip filter' 'ip6 filter'; do\n"+
		"if nft list tables | grep -qx \"table $t\" && ! grep -qx \"table $t\" "+tables+"; then nft delete table $t; fi\n"+
		"done\nrm -f "+tables+"\n"+
		"sysctl -q -p "+sysctls+"\nrm -f "+sysctls+"\nfi")

	e := firstPass(t, h).env(t)
	if st := runReadStep(t, h, "FirewallRule", true); hasBackend(st, "ufw") {
		t.Fatalf("ufw is already on at the start of the test: %v", st.ids())
	}

	r.must(t, "nft list tables > "+tables+"\n"+
		"sed -n 's/^\\([a-z][^= ]*\\) *=.*/\\1/p' /etc/ufw/sysctl.conf | while read -r key; do\n"+
		"printf '%s=%s\\n' \"$key\" \"$(sysctl -n \"$key\")\"\ndone > "+sysctls+"\n"+
		"tar -C /etc -cpf "+saved+" ufw", true)
	// ufw denies incoming connections once it is on: SSH, which the test
	// itself uses, is allowed first.
	r.must(t, "ufw allow 22/tcp >/dev/null\nufw allow 8080/tcp >/dev/null\nufw --force enable >/dev/null", true)
	step := runReadStep(t, h, "FirewallRule", true)
	var ufwRules, ports []string
	for id, st := range step.objects {
		if st["backend"] != "ufw" {
			continue
		}
		if st["active"] != true || st["enabled"] != true {
			t.Errorf("FirewallRule %s = %v, want ufw loaded (active) and enabled", id, st)
		}
		if st["entry"] == "rule" {
			ufwRules = append(ufwRules, id)
			if p, _ := st["port"].(string); st["protocol"] != "tcp" || st["action"] != "accept" {
				t.Errorf("FirewallRule %s = %v, want a rule that accepts tcp", id, st)
			} else {
				ports = append(ports, p)
			}
		}
	}
	slices.Sort(ports)
	// A rule for both address families is two objects with one port.
	if ports = slices.Compact(ports); !slices.Equal(ports, []string{"22", "8080"}) {
		t.Fatalf("ufw rules for the ports %v among %v, want 22 and 8080", ports, step.ids())
	}

	res := e.discover(0, h.name)
	if res.Result != "changed" || res.Generation == nil || *res.Generation != 1 || res.Objects == nil {
		t.Fatalf("after enabling ufw: result = %q, generation = %v; want changed, generation 1", res.Result, res.Generation)
	}
	for _, id := range ufwRules {
		if !slices.Contains(res.Objects.Added, "FirewallRule/"+id) {
			t.Errorf("after enabling ufw: added = %v, want FirewallRule/%s", res.Objects.Added, id)
		}
	}
	if len(ofKind(res.Objects.Removed, "FirewallRule")) != 0 {
		t.Errorf("after enabling ufw: removed = %v, want no firewall rule removed", res.Objects.Removed)
	}
	e.settle(t, h)

	r.must(t, "ufw --force disable >/dev/null", true)
	off := e.discover(0, h.name)
	for _, id := range ufwRules {
		if off.Objects == nil || !slices.Contains(off.Objects.Removed, "FirewallRule/"+id) {
			t.Errorf("after disabling ufw: objects = %+v, want FirewallRule/%s removed", off.Objects, id)
		}
	}
	if hasBackend(runReadStep(t, h, "FirewallRule", true), "ufw") {
		t.Errorf("a disabled ufw is still read")
	}
}

// hasBackend reports whether a step read an object of the firewall view.
func hasBackend(s stepResult, backend string) bool {
	for _, st := range s.objects {
		if st["backend"] == backend {
			return true
		}
	}
	return false
}

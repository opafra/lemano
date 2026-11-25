// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// ufwLive reports whether the kernel has a rule that accepts port 8080
// among ufw's own, which is what ufw loaded and not what its files say.
func ufwLive(h *revertHost) bool {
	h.t.Helper()
	return strings.TrimSpace(h.root("iptables -S ufw-user-input 2>/dev/null | grep -c -e '--dport 8080 -j ACCEPT' || true")) != "0"
}

// TestRevertUfwReload reverts ufw's rule files on a real ufw. The files
// only count once ufw loads them, so a rule added by hand must be gone
// from the kernel afterwards, not only from the file: after a revert that
// is kept, and after a trial that nobody confirms and the host's timer
// undoes (the rule is back in the kernel). With ufw off the plan says the
// rules apply when it is enabled.
//
// Enabling ufw loads kernel modules that change the nf_log settings of
// every network namespace, so the test holds every lab host and forgets
// the shared first discoveries, as TestUfwEnabled does.
func TestRevertUfwReload(t *testing.T) {
	slowScenario(t)
	all := []string{hostRevertDebian, hostRevertRocky, hostRevertUbuntu, hostExportSource, hostExportFresh}
	for _, l := range labHosts(t) {
		all = append(all, l.name)
	}
	leaseExclusive(t, all...)
	t.Cleanup(forgetBaselines)
	r := newRevertCLI(t, hostRevertUbuntu, "", nil)
	h := r.h.with(t)

	const saved, tables, sysctls = "/var/tmp/lemano-revert-ufw.tar", "/var/tmp/lemano-revert-ufw-tables", "/var/tmp/lemano-revert-ufw-sysctl"
	h.cleanup("if [ -f " + saved + " ]; then\n" +
		"ufw --force disable >/dev/null\nrm -rf /etc/ufw\ntar -C /etc -xpf " + saved + "\nrm -f " + saved + "\n" +
		"for t in 'ip filter' 'ip6 filter'; do\n" +
		"if nft list tables | grep -qx \"table $t\" && ! grep -qx \"table $t\" " + tables + "; then nft delete table $t; fi\n" +
		"done\nrm -f " + tables + "\n" +
		"sysctl -q -p " + sysctls + "\nrm -f " + sysctls + "\nfi\n" +
		"rm -rf /var/lib/lemano/trial/* && rmdir /var/lib/lemano/trial /var/lib/lemano 2>/dev/null || true")
	h.root("nft list tables > " + tables + "\n" +
		"sed -n 's/^\\([a-z][^= ]*\\) *=.*/\\1/p' /etc/ufw/sysctl.conf | while read -r key; do\n" +
		"printf '%s=%s\\n' \"$key\" \"$(sysctl -n \"$key\")\"\ndone > " + sysctls + "\n" +
		"tar -C /etc -cpf " + saved + " ufw")

	// SSH, which the test itself uses, stays allowed through ufw's profile
	// for it, so the fresh login after a trial's write works.
	files := "/etc/ufw/user.rules /etc/ufw/user6.rules"
	n := r.drift("ufw allow OpenSSH >/dev/null && ufw default deny incoming >/dev/null && ufw --force enable >/dev/null",
		"ufw allow 8080/tcp >/dev/null")
	if !ufwLive(h) {
		t.Fatalf("the rule added by hand is not in the kernel")
	}

	// A revert that is kept: the rule leaves the kernel with the file.
	res := r.revert(0, n, "/etc/ufw/user.rules", "/etc/ufw/user6.rules", "--trial=2m", "--auto-approve", "--auto-confirm")
	t.Logf("the revert:\n%s", res.Stdout)
	if !strings.Contains(res.Stdout, "ufw (ufw reload)") {
		t.Errorf("the plan does not list the reload of ufw:\n%s", res.Stdout)
	}
	if strings.Contains(h.root("cat "+files), "8080") {
		t.Errorf("the rule is still in ufw's files after the revert")
	}
	if ufwLive(h) {
		t.Errorf("the rule is still in the kernel after the revert: ufw was not reloaded")
	}
	if got := h.root("ufw status | head -1"); !strings.Contains(got, "Status: active") {
		t.Errorf("ufw after the revert: %q, want it active", got)
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("the trial left: %q", left)
	}

	// A trial that nobody confirms: the revert takes the rule out of the
	// kernel, and the host's timer puts the file back and loads it.
	h.root("ufw allow 8080/tcp >/dev/null")
	r.discover()
	start := time.Now()
	hold := func(answer int) {
		if answer != 1 {
			return
		}
		// The second question is on the screen: the files are written and
		// loaded, the timer is armed.
		if ufwLive(h) {
			t.Errorf("the rule is in the kernel while the trial runs")
		}
		deadline := time.Now().Add(4 * time.Minute)
		for !ufwLive(h) {
			if time.Now().After(deadline) {
				t.Errorf("the rule is not back in the kernel 4 minutes after the trial started")
				return
			}
			time.Sleep(2 * time.Second)
		}
		t.Logf("the timer's undo reloaded ufw %s after the start", time.Since(start).Round(time.Second))
	}
	out := r.e.terminalHold(hold, []string{"yes", "yes"}, "revert", r.name, "--to", fmt.Sprint(n), "-f", r.e.targetsDir,
		"/etc/ufw/user.rules", "/etc/ufw/user6.rules", "--trial=1m")
	// The undo may still be at its last steps when the answer comes, so the
	// text says either that it has begun or that it is done.
	if out.Code != 1 || !strings.Contains(out.Stdout, "The trial could not be confirmed") {
		t.Errorf("the late answer: exit %d, want 1 and a line saying the trial could not be confirmed", out.Code)
	}
	if !strings.Contains(h.root("cat /etc/ufw/user.rules"), "8080") {
		t.Errorf("the rule is not back in the file after the timer's undo")
	}
	if left := h.trialLeftovers(); left != "" {
		t.Errorf("the trial left: %q", left)
	}

	// A pass reads what the host did a minute after the window; until it
	// has, a new revert is refused.
	var outcome string
	for deadline := time.Now().Add(3 * time.Minute); outcome != "reverted" && time.Now().Before(deadline); {
		r.discover()
		for _, g := range r.history().Generations {
			if g.Trigger == "trial" && g.Trial != nil {
				outcome = g.Trial.Outcome
			}
		}
		if outcome == "pending" {
			time.Sleep(5 * time.Second)
		}
	}
	if outcome != "reverted" {
		t.Errorf("the trial's outcome is %q, want reverted (the host undid it)", outcome)
	}

	// ufw off: nothing is loaded, and the plan says so.
	m := r.drift("ufw --force disable >/dev/null", "ufw allow 9090/tcp >/dev/null")
	dry := r.revert(0, m, "/etc/ufw/user.rules", "--dry-run")
	if strings.Contains(dry.Stdout, "ufw (ufw reload)") || !strings.Contains(dry.Stdout, "ufw is not enabled: these rules apply when it is enabled") {
		t.Errorf("the plan while ufw is off:\n%s", dry.Stdout)
	}
}

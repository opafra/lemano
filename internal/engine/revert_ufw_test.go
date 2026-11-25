// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestUfwFile(t *testing.T) {
	for p, want := range map[string]bool{
		"/etc/ufw/user.rules": true, "/etc/ufw/user6.rules": true, "/etc/ufw/before.rules": true, "/etc/ufw/before6.rules": true,
		"/etc/ufw/after.rules": true, "/etc/ufw/after6.rules": true, "/etc/ufw/ufw.conf": true, "/etc/ufw/sysctl.conf": true,
		"/etc/ufw/before.init": true, "/etc/ufw/after.init": true, "/etc/default/ufw": true,
		"/etc/ufw/applications.d/openssh-server": false, "/etc/ufw/user.rules.bak": false, "/etc/ufw/other.rules": false,
		"/etc/ufw/sub/user.rules": false, "/etc/hosts": false,
	} {
		if got := ufwFile(p); got != want {
			t.Errorf("ufwFile(%q) = %v, want %v", p, got, want)
		}
	}
}

// ufwReverted is a host whose ufw rules changed by hand after the first
// generation, and a revert of them.
func ufwReverted(t *testing.T, on bool, paths ...string) (*v1alpha1.RevertPlan, *simHost) {
	t.Helper()
	h, host, _ := newRevertHarness(t)
	host.ufwOn = on
	host.set("/etc/ufw/user.rules", "-A ufw-user-input -p tcp --dport 22 -j ACCEPT\n", "0640")
	host.set("/etc/hosts", "127.0.0.1 localhost\n", "0644")
	discoverSim(t, h)
	host.set("/etc/ufw/user.rules", "-A ufw-user-input -p tcp --dport 22 -j ACCEPT\n-A ufw-user-input -p tcp --dport 8080 -j ACCEPT\n", "0640")
	host.set("/etc/hosts", "127.0.0.1 localhost\n10.0.0.9 evil\n", "0644")
	discoverSim(t, h)
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, Paths: paths}, &prompts{approve: true, keep: true})
	return resp.Plan, host
}

// A revert of ufw's rule files reloads ufw, after the writes, because the
// files only count once ufw loads them and its unit has no reload.
func TestRevertUfwFilesReloadUfw(t *testing.T) {
	plan, host := ufwReverted(t, true, "/etc/ufw/user.rules")
	c := change(t, plan, "Service/ufw")
	if c.Op != v1alpha1.OpReload || c.Skip != "" || c.Result != v1alpha1.ResultApplied {
		t.Errorf("the reload of ufw = %+v, want an applied reload", c)
	}
	last := plan.Changes[len(plan.Changes)-1]
	if last.ID != "Service/ufw" {
		t.Errorf("the last change is %s, want the reload of ufw after the writes", last.ID)
	}
	if f := change(t, plan, "File//etc/ufw/user.rules"); f.Note != "" {
		t.Errorf("a file written while ufw is on carries the note %q", f.Note)
	}
	calls := host.calls("write")
	if len(calls) == 0 || !strings.Contains(string(calls[0].stdin), "R\tufw.service\n") {
		t.Errorf("the write step was not asked to reload ufw.service: %+v", calls)
	}
}

// With ufw off nothing is loaded: no reload is planned and the files say
// when the rules apply.
func TestRevertUfwFilesWhileUfwIsOff(t *testing.T) {
	plan, host := ufwReverted(t, false, "/etc/ufw/user.rules")
	for _, c := range plan.Changes {
		if c.ID == "Service/ufw" {
			t.Errorf("a reload of ufw is planned while ufw is off: %+v", c)
		}
	}
	if f := change(t, plan, "File//etc/ufw/user.rules"); !strings.Contains(f.Note, "when it is enabled") {
		t.Errorf("the file's note = %q, want it to say the rules apply when ufw is enabled", f.Note)
	}
	for _, c := range host.calls("write") {
		if strings.Contains(string(c.stdin), "ufw.service") {
			t.Errorf("the write step reloads ufw: %q", c.stdin)
		}
	}
}

// Other files do not reload ufw.
func TestRevertOtherFilesDoNotReloadUfw(t *testing.T) {
	plan, _ := ufwReverted(t, true, "/etc/hosts")
	for _, c := range plan.Changes {
		if c.ID == "Service/ufw" {
			t.Errorf("a revert of /etc/hosts plans %+v", c)
		}
	}
}

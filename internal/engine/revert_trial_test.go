// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/store"
)

// trialHarness is a revert harness with an sshd configuration changed by
// hand since generation 0, a fake clock and a sleep that moves it.
func trialHarness(t *testing.T) (*harness, *simHost, *int) {
	t.Helper()
	h, host, _ := newRevertHarness(t)
	clock := &fakeClock{t: time.Now()}
	h.eng.now = clock.now
	sleeps := new(int)
	h.eng.sleep = func(_ context.Context, d time.Duration) error {
		*sleeps++
		clock.t = clock.t.Add(d)
		return nil
	}
	host.set("/etc/ssh/sshd_config", "PermitRootLogin no\n", "0644")
	discoverSim(t, h)
	host.set("/etc/ssh/sshd_config", "PermitRootLogin yes\n", "0644")
	discoverSim(t, h)
	return h, host, sleeps
}

func lastGeneration(t *testing.T, h *harness) v1alpha1.GenerationSummary {
	t.Helper()
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	return hist.Generations[len(hist.Generations)-1]
}

// An answer other than yes to "Keep these changes?" undoes the trial at
// once, and the outcome is recorded; the host's timer is only the
// fallback.
func TestTrialNotKeptIsUndoneAtOnce(t *testing.T) {
	h, host, _ := trialHarness(t)
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true, keep: false})
	if resp.Trial == nil || resp.Trial.Outcome != v1alpha1.TrialUndone || host.undone != 1 {
		t.Fatalf("trial = %+v, %d undos, want undone at once", resp.Trial, host.undone)
	}
	if got, _ := host.get("/etc/ssh/sshd_config"); string(got.content) != "PermitRootLogin yes\n" || host.trial != nil {
		t.Errorf("after the undo the host has %q, trial %v", got.content, host.trial)
	}
	hist, _ := h.eng.History(t.Context(), "web-07", false)
	var outcome v1alpha1.GenerationSummary
	for _, g := range hist.Generations {
		if g.Trial != nil && g.Trial.Outcome == store.TrialUndone {
			outcome = g
		}
	}
	if outcome.Summary != "trial of the revert to 0 not kept: undone at once" {
		t.Errorf("history has no undone trial: %+v", hist.Generations)
	}
	if p, _ := h.eng.pendingTrial(t.Context(), "web-07"); p != nil {
		t.Error("the undone trial is still pending")
	}
}

// When the fresh login fails, the trial is undone through the write's
// own session, which the new configuration did not cut.
func TestTrialLockoutUndoneThroughTheWriteSession(t *testing.T) {
	h, host, sleeps := trialHarness(t)
	host.loginFails = true
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true, keep: true})
	if resp.Trial == nil || resp.Trial.LoginError == nil || resp.Trial.Outcome != v1alpha1.TrialUndone || host.undone != 1 {
		t.Fatalf("trial = %+v, want a failed login and an undo at once", resp.Trial)
	}
	if *sleeps != 0 {
		t.Errorf("a refused authentication was tried again %d times", *sleeps)
	}
	if got, _ := host.get("/etc/ssh/sshd_config"); string(got.content) != "PermitRootLogin yes\n" {
		t.Errorf("the lockout was not undone: %q", got.content)
	}
}

// sshd refuses connections for a moment while it reloads: the fresh login
// is tried again, within a bound, before access is taken as lost.
func TestFreshLoginRetriesWhileSSHDReloads(t *testing.T) {
	h, host, sleeps := trialHarness(t)
	host.refuseOpens = 3
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true, keep: true})
	if resp.Trial == nil || resp.Trial.LoginError != nil || resp.Trial.Outcome != v1alpha1.TrialConfirmed {
		t.Fatalf("trial = %+v, want confirmed after the retries", resp.Trial)
	}
	if *sleeps != 3 {
		t.Errorf("%d waits, want 3", *sleeps)
	}

	// Refused for longer than the bound: access is lost.
	h2, host2, sleeps2 := trialHarness(t)
	host2.refuseOpens = 100
	host2.undoFails = true
	resp = h2.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true, keep: true})
	if resp.Trial == nil || resp.Trial.LoginError == nil {
		t.Fatalf("trial = %+v, want the login given up", resp.Trial)
	}
	if *sleeps2 < 3 || *sleeps2 > 10 {
		t.Errorf("%d waits, want a few within %s", *sleeps2, freshLoginWait)
	}
}

// The fresh login's check runs under sudo, as the write did: a reverted
// sudoers file that took the account's rule away is caught before the
// change is kept.
func TestFreshLoginChecksSudo(t *testing.T) {
	h, host, _ := trialHarness(t)
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true, keep: true})
	if resp.Trial == nil || resp.Trial.Outcome != v1alpha1.TrialConfirmed {
		t.Fatalf("trial = %+v, want confirmed", resp.Trial)
	}
	logins := host.calls("login")
	if len(logins) == 0 {
		t.Fatal("no fresh login was made")
	}
	for _, c := range logins {
		if c.sudo != connector.SudoRequired {
			t.Errorf("the fresh login's check ran with sudo mode %v, want the write's", c.sudo)
		}
	}
}

// A trial whose run applied nothing (every file changed since the
// preview) is cancelled at once, not left armed.
func TestTrialThatAppliedNothingIsCancelled(t *testing.T) {
	h, host, _ := trialHarness(t)
	host.beforeWrite = func(h *simHost) {
		h.mu.Lock()
		h.files["/etc/ssh/sshd_config"] = simFile{content: []byte("edited\n"), mode: "0644", owner: "root", group: "root"}
		h.mu.Unlock()
	}
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true, keep: true})
	if host.trial != nil {
		t.Error("the trial stays armed on the host")
	}
	if resp.Trial != nil || resp.Status != "failed" {
		t.Errorf("trial %+v, status %s; want no trial, failed", resp.Trial, resp.Status)
	}
	if g := lastGeneration(t, h); g.Trigger == "trial" {
		t.Errorf("last generation %+v: a trial that changed nothing", g)
	}
	if p, _ := h.eng.pendingTrial(t.Context(), "web-07"); p != nil {
		t.Error("a pending trial is recorded")
	}
}

func TestAccessFiles(t *testing.T) {
	for _, p := range []string{
		"/etc/ssh/sshd_config", "/etc/ssh/sshd_config.d/10.conf", "/etc/sudoers", "/etc/sudoers.d/ops",
		"/etc/pam.d/sshd", "/etc/nftables.conf", "/etc/ufw/user.rules", "/root/.ssh/authorized_keys",
		"/etc/passwd", "/etc/shadow", "/etc/group", "/etc/gshadow", "/etc/nsswitch.conf",
		"/etc/security/access.conf", "/etc/security/limits.d/90.conf", "/etc/hosts.allow", "/etc/hosts.deny",
		"/etc/systemd/system/ssh.socket.d/listen.conf", "/etc/systemd/system/ssh.socket", "/etc/systemd/system/sshd.socket.d/x.conf",
		"/etc/systemd/system/ssh.service.d/x.conf", "/etc/systemd/system/sshd.service",
	} {
		if !accessFile(p) {
			t.Errorf("%s gets no trial", p)
		}
	}
	for _, p := range []string{"/etc/hosts", "/etc/motd", "/etc/passwd-", "/etc/securityx"} {
		if accessFile(p) {
			t.Errorf("%s gets a trial", p)
		}
	}
}

// Reverting a file that decides where the SSH server listens runs as a
// trial and restarts the server in the same write step, with no --reload.
func TestRevertOfSocketDropInRestartsSSH(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	const dropin = "/etc/systemd/system/ssh.socket.d/listen.conf"
	host.set(dropin, "[Socket]\nListenStream=\nListenStream=22\n", "0644")
	host.services["ssh"] = "/usr/lib/systemd/system/ssh.service"
	discoverSim(t, h)
	host.set(dropin, "[Socket]\nListenStream=\nListenStream=2222\n", "0644")
	discoverSim(t, h)
	p := &prompts{approve: true, keep: true}
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, p)
	if resp.Plan.Trial == nil {
		t.Fatal("no trial for a socket drop-in")
	}
	c := change(t, resp.Plan, "Service/ssh")
	if c.Op != v1alpha1.OpReload || c.Note == "" {
		t.Errorf("service change = %+v, want a restart with a note about the port", c)
	}
	if rec := string(host.calls("write")[0].stdin); !strings.HasSuffix(rec, "R\tssh.service\n") {
		t.Errorf("records = %q, want the restart of ssh.service last", rec)
	}
}

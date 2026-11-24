// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/canonical"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

func revertTarget() targets.Target { return target("web-07", nil) }

// discoverSim runs one pass and fails the test unless it wrote or kept a
// generation.
func discoverSim(t *testing.T, h *harness) v1alpha1.DiscoverResult {
	t.Helper()
	r := h.discoverFull(t, revertTarget())
	if r.Error != nil {
		t.Fatalf("discover: %s", r.Error.Message)
	}
	return r
}

func (h *harness) revert(t *testing.T, req v1alpha1.RevertRequest, p *prompts) *v1alpha1.RevertResponse {
	t.Helper()
	req.Name = "web-07"
	if req.Content == "" {
		req.Content = v1alpha1.ContentSafe
	}
	resp, err := h.eng.Revert(t.Context(), RevertInput{Targets: []targets.Target{revertTarget()}, Request: req}, p)
	if err != nil {
		t.Fatalf("Revert: %v", err)
	}
	return resp
}

func change(t *testing.T, plan *v1alpha1.RevertPlan, id string) v1alpha1.RevertChange {
	t.Helper()
	for _, c := range plan.Changes {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("the plan has no change %s; it has %v", id, plan.Changes)
	return v1alpha1.RevertChange{}
}

func sum(s string) string {
	d := sha256.Sum256([]byte(s))
	return hex.EncodeToString(d[:])
}

// A first generation, then changes by hand: content, mode, a deleted
// file, an added file.
func setupChanged(t *testing.T) (*harness, *simHost) {
	t.Helper()
	h, host, _ := newRevertHarness(t)
	host.set("/etc/hosts", "127.0.0.1 localhost\n", "0644")
	host.set("/etc/app/secret.conf", "token=first-secret\n", "0600")
	host.set("/etc/motd", "welcome\n", "0644")
	discoverSim(t, h)
	host.set("/etc/hosts", "127.0.0.1 localhost\n10.0.0.9 evil\n", "0644")
	host.set("/etc/app/secret.conf", "token=second-secret\n", "0640")
	host.mu.Lock()
	delete(host.files, "/etc/motd")
	host.mu.Unlock()
	host.set("/etc/added.conf", "added later\n", "0644")
	discoverSim(t, h)
	return h, host
}

func TestRevertRestoresFiles(t *testing.T) {
	h, host := setupChanged(t)
	p := &prompts{approve: true}
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, p)
	if len(p.plans) != 1 {
		t.Fatalf("approval asked %d times, want once", len(p.plans))
	}
	plan := resp.Plan
	if plan.To != 0 || plan.Live != 1 {
		t.Errorf("plan to %d from live %d, want 0 from 1", plan.To, plan.Live)
	}
	hosts := change(t, plan, "File//etc/hosts")
	if hosts.Op != v1alpha1.OpUpdate || hosts.Content == nil || !strings.Contains(hosts.Content.Unified, "-10.0.0.9 evil") {
		t.Errorf("hosts change = %+v, want an update whose diff removes the added line", hosts)
	}
	secret := change(t, plan, "File//etc/app/secret.conf")
	if secret.Content == nil || secret.Content.Reason != v1alpha1.ContentNotShownRestricted || secret.Content.Unified != "" {
		t.Errorf("secret change content = %+v, want not shown (restricted)", secret.Content)
	}
	if len(secret.Fields) != 1 || secret.Fields[0].Path != "/status/mode" || string(secret.Fields[0].To) != `"0600"` {
		t.Errorf("secret fields = %+v, want the mode back to 0600", secret.Fields)
	}
	if c := change(t, plan, "File//etc/motd"); c.Op != v1alpha1.OpCreate || c.Skip != "" || c.Content == nil || !strings.Contains(c.Content.Unified, "+welcome") {
		t.Errorf("motd = %+v, want created again", c)
	}
	if c := change(t, plan, "File//etc/added.conf"); c.Op != v1alpha1.OpDelete || c.Skip != v1alpha1.SkipAdded {
		t.Errorf("added.conf = %+v, want listed as added and kept", c)
	}

	for path, want := range map[string]simFile{
		"/etc/hosts":           {content: []byte("127.0.0.1 localhost\n"), mode: "0644"},
		"/etc/app/secret.conf": {content: []byte("token=first-secret\n"), mode: "0600"},
		"/etc/motd":            {content: []byte("welcome\n"), mode: "0644"},
		"/etc/added.conf":      {content: []byte("added later\n"), mode: "0644"},
	} {
		got, ok := host.get(path)
		if !ok || !bytes.Equal(got.content, want.content) || got.mode != want.mode || got.owner != "root" {
			t.Errorf("%s on the host = %+v (present %v), want %q mode %s", path, got, ok, want.content, want.mode)
		}
	}
	if resp.Generation == nil || *resp.Generation != 2 || resp.Status != "complete" {
		t.Fatalf("revert recorded as %v (%s), want generation 2, complete", resp.Generation, resp.Status)
	}
	g, err := h.store.Generation(t.Context(), "web-07", 2)
	if err != nil {
		t.Fatal(err)
	}
	g0, _ := h.store.Generation(t.Context(), "web-07", 0)
	if g.Trigger.Type != store.TriggerRevert || g.Source == nil || g.Source.Seq != 0 || g.Source.Hash != g0.Hash {
		t.Errorf("generation 2 trigger %s source %+v, want a revert of generation 0 with its hash", g.Trigger.Type, g.Source)
	}
	results := map[string]string{}
	for _, c := range g.Changes {
		results[c.ID] = c.Result + "/" + c.Reason
	}
	want := map[string]string{
		"File//etc/hosts": "applied/", "File//etc/app/secret.conf": "applied/", "File//etc/motd": "applied/",
		"File//etc/added.conf": "skipped/added",
	}
	for id, w := range want {
		if results[id] != w {
			t.Errorf("recorded change %s = %q, want %q", id, results[id], w)
		}
	}
	// A pass then records the state the revert left.
	if resp.After == nil || resp.After.Generation == nil || *resp.After.Generation != 3 {
		t.Fatalf("after = %+v, want a pass that wrote generation 3", resp.After)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	line := hist.Generations[2]
	if line.Trigger != "revert" || line.Summary != "reverted to 0: 3 applied, 1 skipped; approved: --auto-approve" || line.Approval != "auto-approve" || line.Source == nil || *line.Source != 0 {
		t.Errorf("history line = %+v, want reverted to 0", line)
	}
	if hist.Generations[3].Trigger != "discover" {
		t.Errorf("generation 3 trigger = %s, want discover", hist.Generations[3].Trigger)
	}
	// The changes Lemano made are not attributed to anyone.
	g3, _ := h.store.Generation(t.Context(), "web-07", 3)
	if len(g3.Attribution) != 0 {
		t.Errorf("the pass after the revert attributed %d changes Lemano made itself", len(g3.Attribution))
	}
	if strings.Contains(h.logs.String(), "secret") || bytes.Contains(h.storeBytes(t), []byte("first-secret")) {
		t.Error("a file's content is in the logs or in the store in clear")
	}
}

// The write records carry, for each file, the SHA-256 of the live content
// as the fresh pass read it, so the host refuses a file changed since.
func TestRevertSendsLiveFingerprints(t *testing.T) {
	h, host := setupChanged(t)
	h.revert(t, v1alpha1.RevertRequest{To: 0, DeleteAdded: true}, &prompts{approve: true})
	w := host.calls("write")
	if len(w) != 1 {
		t.Fatalf("%d write steps, want 1", len(w))
	}
	rec := string(w[0].stdin)
	for _, want := range []string{
		"W\t" + b64("/etc/hosts") + "\t0644\troot\troot\t" + sum("127.0.0.1 localhost\n10.0.0.9 evil\n") + "\t-\t" + b64("127.0.0.1 localhost\n") + "\n",
		"W\t" + b64("/etc/motd") + "\t0644\troot\troot\t" + expectAbsent + "\t-\t",
		"D\t" + b64("/etc/added.conf") + "\t" + sum("added later\n") + "\n",
	} {
		if !strings.Contains(rec, want) {
			t.Errorf("the records lack %q:\n%s", want, rec)
		}
	}
	// One step writes many files: it runs under the pass timeout, not the
	// command timeout.
	if want := revertTarget().Connector.Timeouts.WithDefaults().Pass; w[0].timeout != want {
		t.Errorf("the write step ran with timeout %s, want the pass timeout %s", w[0].timeout, want)
	}
	if w[0].sudo != connector.SudoRequired {
		t.Errorf("the write step ran with sudo %v, want required", w[0].sudo)
	}
	if _, ok := host.get("/etc/added.conf"); ok {
		t.Error("--delete-added kept the added file")
	}
}

func TestRevertStaleFileRefused(t *testing.T) {
	h, host := setupChanged(t)
	host.beforeWrite = func(h *simHost) {
		h.mu.Lock()
		h.files["/etc/hosts"] = simFile{content: []byte("edited after the preview\n"), mode: "0644", owner: "root", group: "root"}
		h.mu.Unlock()
	}
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true})
	c := change(t, resp.Plan, "File//etc/hosts")
	if c.Result != v1alpha1.ResultSkipped || c.Reason != v1alpha1.ReasonChangedSincePreview {
		t.Errorf("hosts = %s (%s), want skipped as changed since the preview", c.Result, c.Reason)
	}
	if got, _ := host.get("/etc/hosts"); string(got.content) != "edited after the preview\n" {
		t.Errorf("the edited file was overwritten: %q", got.content)
	}
	if got, _ := host.get("/etc/motd"); string(got.content) != "welcome\n" {
		t.Error("the other files were not written")
	}
	if resp.Status != "partial" {
		t.Errorf("status = %s, want partial", resp.Status)
	}
}

func TestRevertDryRunAndCancel(t *testing.T) {
	h, host := setupChanged(t)
	p := &prompts{}
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, DryRun: true}, p)
	if len(p.plans) != 0 || resp.Written || len(host.calls("write")) != 0 || resp.Plan.Pending() != 3 {
		t.Errorf("dry run: asked %d, written %v, %d write steps, %d pending", len(p.plans), resp.Written, len(host.calls("write")), resp.Plan.Pending())
	}
	resp = h.revert(t, v1alpha1.RevertRequest{To: 0}, p)
	if !resp.Cancelled || resp.Written || len(host.calls("write")) != 0 {
		t.Errorf("not approved: cancelled %v, written %v, %d write steps", resp.Cancelled, resp.Written, len(host.calls("write")))
	}
	hist, _ := h.eng.History(t.Context(), "web-07", false)
	for _, g := range hist.Generations {
		if g.Trigger == "revert" {
			t.Errorf("generation %d is a revert, but nothing was approved", g.Seq)
		}
	}
}

func TestRevertNoWriteStep(t *testing.T) {
	h, _ := setupChanged(t)
	h.eng.writeStep = nil
	_, err := h.eng.Revert(t.Context(), RevertInput{Targets: []targets.Target{revertTarget()}, Request: v1alpha1.RevertRequest{Name: "web-07", To: 0}}, &prompts{approve: true})
	if !errors.Is(err, ErrNoWriteStep) {
		t.Errorf("err = %v, want ErrNoWriteStep", err)
	}
}

func TestRevertValidatorFailure(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.set("/etc/ssh/sshd_config", "INVALID option\n", "0644")
	host.services["ssh"] = "/usr/lib/systemd/system/ssh.service"
	discoverSim(t, h)
	host.set("/etc/ssh/sshd_config", "PermitRootLogin no\n", "0644")
	discoverSim(t, h)
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, Trial: v1alpha1.TrialOff}, &prompts{approve: true})
	c := change(t, resp.Plan, "File//etc/ssh/sshd_config")
	if c.Validator != "sshd" || c.Result != v1alpha1.ResultFailed || len(c.UsedBy) != 1 || c.UsedBy[0] != "ssh" {
		t.Errorf("sshd_config = %+v, want checked by sshd, failed, used by ssh", c)
	}
	if c.Content == nil || c.Content.Reason != v1alpha1.ContentNotShownSensitive {
		t.Errorf("sshd_config content = %+v, want not shown (sensitive)", c.Content)
	}
	if got, _ := host.get("/etc/ssh/sshd_config"); string(got.content) != "PermitRootLogin no\n" {
		t.Errorf("the live file changed: %q", got.content)
	}
	if resp.Status != "failed" {
		t.Errorf("status = %s, want failed", resp.Status)
	}
}

func TestRevertSysctl(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.set("/etc/sysctl.d/90-forward.conf", "net.ipv4.ip_forward = 0\n", "0644")
	host.sysctls["net.ipv4.ip_forward"] = "0"
	host.persisted["net.ipv4.ip_forward"] = "/etc/sysctl.d/90-forward.conf"
	host.sysctls["vm.swappiness"] = "60"
	discoverSim(t, h)
	host.set("/etc/sysctl.d/90-forward.conf", "net.ipv4.ip_forward = 1\n", "0644")
	host.sysctls["net.ipv4.ip_forward"] = "1"
	host.sysctls["vm.swappiness"] = "10"
	discoverSim(t, h)

	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, SysctlKeys: []string{"net.ipv4.ip_forward"}}, &prompts{approve: true})
	c := change(t, resp.Plan, "Sysctl/net.ipv4.ip_forward")
	if c.Live == nil || c.Live.From != "1" || c.Live.To != "0" || c.Persisted == nil || c.Persisted.From != "1" || c.Persisted.To != "0" {
		t.Errorf("sysctl change = %+v, want live and at boot 1 -> 0", c)
	}
	f := change(t, resp.Plan, "File//etc/sysctl.d/90-forward.conf")
	if f.Result != v1alpha1.ResultApplied || len(f.SetsSysctl) != 1 {
		t.Errorf("the file that sets it = %+v, want applied", f)
	}
	if host.sysctls["net.ipv4.ip_forward"] != "0" || host.sysctls["vm.swappiness"] != "10" {
		t.Errorf("sysctls = %v, want ip_forward back to 0 and swappiness untouched", host.sysctls)
	}
	if got, _ := host.get("/etc/sysctl.d/90-forward.conf"); string(got.content) != "net.ipv4.ip_forward = 0\n" {
		t.Errorf("the persisted value was not reverted: %q", got.content)
	}
	if !strings.Contains(string(host.calls("write")[0].stdin), "S\tnet.ipv4.ip_forward\t"+b64("0")+"\n") {
		t.Error("no S record sets the live value")
	}
}

func TestRevertTrialConfirmed(t *testing.T) {
	h, host, sc := newRevertHarness(t)
	host.set("/etc/ssh/sshd_config", "PermitRootLogin no\n", "0644")
	host.services["ssh"] = "/usr/lib/systemd/system/ssh.service"
	discoverSim(t, h)
	host.set("/etc/ssh/sshd_config", "PermitRootLogin yes\n", "0644")
	discoverSim(t, h)
	opensBefore := sc.opens
	p := &prompts{approve: true, keep: true}
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, Reloads: []string{"sshd"}}, p)
	if resp.Plan.Trial == nil || resp.Plan.Trial.Window != "5m0s" || resp.Plan.Trial.Asked {
		t.Fatalf("plan trial = %+v, want an automatic trial of 5m", resp.Plan.Trial)
	}
	rec := string(host.calls("write")[0].stdin)
	if !strings.HasPrefix(rec, "T\t"+resp.Trial.ID+"\t300\n") || !strings.HasSuffix(rec, "R\tssh.service\n") {
		t.Errorf("records = %q, want the trial first and the reload of ssh.service last", rec)
	}
	if len(host.calls("login")) != 1 || len(p.trials) != 1 {
		t.Errorf("%d fresh logins, %d questions, want 1 each", len(host.calls("login")), len(p.trials))
	}
	// The pass, the write, the fresh login and the last pass each open a
	// connection of their own.
	if n := sc.opens - opensBefore; n != 4 {
		t.Errorf("%d connections opened, want 4", n)
	}
	if host.trial != nil || resp.Trial.Outcome != v1alpha1.TrialConfirmed {
		t.Errorf("trial on host %v, outcome %s, want confirmed and removed", host.trial, resp.Trial.Outcome)
	}
	hist, _ := h.eng.History(t.Context(), "web-07", false)
	var triggers []string
	for _, g := range hist.Generations {
		triggers = append(triggers, g.Trigger)
	}
	if got := strings.Join(triggers, ","); got != "discover,discover,trial,trial,discover" {
		t.Errorf("triggers = %s", got)
	}
	if hist.Generations[3].Summary != "trial of the revert to 0 confirmed (kept: yes typed at a terminal)" || hist.Generations[3].Approval != "typed" || !strings.HasPrefix(hist.Generations[2].Summary, "reverted to 0 as a trial until ") {
		t.Errorf("history = %q / %q", hist.Generations[2].Summary, hist.Generations[3].Summary)
	}
}

func TestRevertTrialUndoneByTheHost(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	clock := &fakeClock{t: time.Now()}
	h.eng.now = clock.now
	host.set("/etc/ssh/sshd_config", "PermitRootLogin no\n", "0644")
	discoverSim(t, h)
	host.set("/etc/ssh/sshd_config", "PermitRootLogin yes\n", "0644")
	discoverSim(t, h)
	host.loginFails = true
	// The write session cannot undo either: only the host's timer is left.
	host.undoFails = true
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, TrialWindow: "5m", Trial: v1alpha1.TrialOn}, &prompts{approve: true, keep: true})
	if resp.Trial == nil || resp.Trial.LoginError == nil || resp.After != nil {
		t.Fatalf("trial = %+v, after = %+v, want a failed fresh login and no last pass", resp.Trial, resp.After)
	}
	// Within the window another revert is refused.
	host.loginFails = false
	_, err := h.eng.Revert(t.Context(), RevertInput{Targets: []targets.Target{revertTarget()}, Request: v1alpha1.RevertRequest{Name: "web-07", To: 0}}, &prompts{approve: true})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "not confirmed") {
		t.Errorf("revert during the window: %v, want refused", err)
	}
	ae := APIError(err)
	if ae.Reason != v1alpha1.ReasonTrialPending || ae.Target != "web-07" || ae.Details == nil ||
		ae.Details.Generation == nil || *ae.Details.Generation != 2 || ae.Details.EndsAt == nil || !ae.Details.EndsAt.After(clock.t) {
		t.Errorf("revert during the window: error = %+v, details %+v; want TrialPending with the generation and when it ends", ae, ae.Details)
	}
	// The window ends, the host undoes, the next pass records it.
	host.fireTimer()
	clock.t = clock.t.Add(5*time.Minute + trialMargin + time.Second)
	discoverSim(t, h)
	hist, _ := h.eng.History(t.Context(), "web-07", false)
	last := hist.Generations[len(hist.Generations)-1]
	if last.Trigger != "trial" || last.Trial == nil || last.Trial.Outcome != store.TrialReverted {
		t.Errorf("last generation = %+v, want the trial recorded as undone by the host", last)
	}
	if p, _ := h.eng.pendingTrial(t.Context(), "web-07"); p != nil {
		t.Error("the trial is still pending")
	}
}

func TestRevertTrialRefusedByHost(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.set("/etc/sudoers.d/ops", "ops ALL=(ALL) ALL\n", "0440")
	discoverSim(t, h)
	host.set("/etc/sudoers.d/ops", "ops ALL=(ALL) NOPASSWD: ALL\n", "0440")
	discoverSim(t, h)
	host.noTimer = true
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true})
	c := change(t, resp.Plan, "File//etc/sudoers.d/ops")
	if c.Result != v1alpha1.ResultSkipped || !strings.Contains(c.Reason, "trial could not be set up") || c.Validator != "sudoers" {
		t.Errorf("sudoers file = %+v, want skipped: no trial", c)
	}
	if resp.Status != "failed" || resp.Trial != nil {
		t.Errorf("status %s trial %+v, want failed without a trial", resp.Status, resp.Trial)
	}
	if got, _ := host.get("/etc/sudoers.d/ops"); !strings.Contains(string(got.content), "NOPASSWD") {
		t.Error("the file was written without a trial")
	}
}

func TestRevertPrivilegeUser(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	tg := revertTarget()
	tg.Connector.Privilege = targets.PrivilegeUser
	host.privilege = connector.PrivilegeUser
	host.set("/etc/root.conf", "a\n", "0644")
	host.files["/etc/mine.conf"] = simFile{content: []byte("a\n"), mode: "0644", owner: "lemano", group: "lemano"}
	host.sysctls["vm.swappiness"] = "60"
	if r := h.discoverFull(t, tg); r.Error != nil {
		t.Fatal(r.Error.Message)
	}
	host.set("/etc/root.conf", "b\n", "0644")
	host.files["/etc/mine.conf"] = simFile{content: []byte("b\n"), mode: "0644", owner: "lemano", group: "lemano"}
	host.sysctls["vm.swappiness"] = "10"
	h.discoverFull(t, tg)
	resp, err := h.eng.Revert(t.Context(), RevertInput{Targets: []targets.Target{tg}, Request: v1alpha1.RevertRequest{Name: "web-07", To: 0}}, &prompts{approve: true})
	if err != nil {
		t.Fatal(err)
	}
	if c := change(t, resp.Plan, "File//etc/root.conf"); c.Skip != v1alpha1.SkipNeedsRoot {
		t.Errorf("root's file = %+v, want skipped: needs root", c)
	}
	if c := change(t, resp.Plan, "Sysctl/vm.swappiness"); c.Skip != v1alpha1.SkipNeedsRoot {
		t.Errorf("sysctl = %+v, want skipped: needs root", c)
	}
	if c := change(t, resp.Plan, "File//etc/mine.conf"); c.Result != v1alpha1.ResultApplied {
		t.Errorf("the login's own file = %+v, want applied", c)
	}
	if w := host.calls("write"); len(w) != 1 || w[0].sudo != connector.SudoNever {
		t.Errorf("write steps = %+v, want one without sudo", w)
	}
}

func TestRevertRequestChecks(t *testing.T) {
	h, host := setupChanged(t)
	host.services["ssh"] = "/usr/lib/systemd/system/ssh.service"
	discoverSim(t, h)
	for _, tt := range []struct {
		name string
		req  v1alpha1.RevertRequest
		want string
	}{
		{"unknown generation", v1alpha1.RevertRequest{To: 99}, "generation 99"},
		{"relative path", v1alpha1.RevertRequest{To: 0, Paths: []string{"etc/hosts"}}, "absolute"},
		{"path not known", v1alpha1.RevertRequest{To: 0, Paths: []string{"/etc/nothing"}}, "neither generation 0"},
		{"window too long", v1alpha1.RevertRequest{To: 0, Trial: v1alpha1.TrialOn, TrialWindow: "2h"}, "out of range"},
		{"unknown service", v1alpha1.RevertRequest{To: 0, Reloads: []string{"nginx"}}, "no such service"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.Name = "web-07"
			_, err := h.eng.Revert(t.Context(), RevertInput{Targets: []targets.Target{revertTarget()}, Request: tt.req}, &prompts{approve: true})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one naming %q", err, tt.want)
			}
		})
	}
	if len(host.calls("write")) != 0 {
		t.Error("a refused request wrote on the host")
	}
}

// Reverting to the live state itself has nothing to do: no question, no
// write, no generation.
func TestRevertNothingToDo(t *testing.T) {
	h, host := setupChanged(t)
	p := &prompts{approve: true}
	resp := h.revert(t, v1alpha1.RevertRequest{To: 1}, p)
	if resp.Plan.Pending() != 0 || len(p.plans) != 0 || resp.Written || len(host.calls("write")) != 0 {
		t.Errorf("revert to the live generation: %d pending, asked %d, written %v", resp.Plan.Pending(), len(p.plans), resp.Written)
	}
}

// A file to create again is shown under the rules of a diff: the lines of
// a world-readable file, only a reason for one that only some users can
// read or that holds sealed text.
func TestRevertCreatedFileContentFollowsTheDiffRules(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.set("/etc/open.conf", "open=1\n", "0644")
	host.set("/etc/app/closed.conf", "token=first-secret\n", "0600")
	host.set("/etc/sudoers.d/90-local", "lemano ALL=(ALL) ALL\n", "0644")
	discoverSim(t, h)
	host.mu.Lock()
	delete(host.files, "/etc/open.conf")
	delete(host.files, "/etc/app/closed.conf")
	delete(host.files, "/etc/sudoers.d/90-local")
	host.mu.Unlock()
	discoverSim(t, h)

	plan := h.revert(t, v1alpha1.RevertRequest{To: 0, DryRun: true}, &prompts{}).Plan
	if c := change(t, plan, "File//etc/open.conf"); c.Content == nil || !strings.Contains(c.Content.Unified, "+open=1") {
		t.Errorf("open.conf = %+v, want its lines", c.Content)
	}
	for id, reason := range map[string]string{
		"File//etc/app/closed.conf":    v1alpha1.ContentNotShownRestricted,
		"File//etc/sudoers.d/90-local": v1alpha1.ContentNotShownSensitive,
	} {
		if c := change(t, plan, id); c.Content == nil || c.Content.Reason != reason || c.Content.Unified != "" {
			t.Errorf("%s content = %+v, want not shown (%s)", id, c.Content, reason)
		}
	}
	all := h.revert(t, v1alpha1.RevertRequest{To: 0, DryRun: true, Content: v1alpha1.ContentAll}, &prompts{}).Plan
	if c := change(t, all, "File//etc/app/closed.conf"); c.Content == nil || !strings.Contains(c.Content.Unified, "+token=first-secret") {
		t.Errorf("closed.conf with all content = %+v, want its lines", c.Content)
	}
}

// Naming something that is not a file or a kernel parameter is refused
// with the kind named and what the command covers.
func TestRevertNameOfAnotherKind(t *testing.T) {
	in := planInput{
		n:    store.Generation{Seq: 3, Objects: map[string]canonical.Digest{"Package/tree": {}}},
		live: map[string]canonical.Digest{"Service/tree": {}},
	}
	err := notRevertableErr(in, "tree", "a file")
	for _, want := range []string{"Package or Service object", "not a file", "files and kernel parameters only", "packages, users, groups, services, firewall rules and mounts are not reverted"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want one saying %q", err, want)
		}
	}
	err = notRevertableErr(in, "/usr/bin/tree", "a file")
	for _, want := range []string{"neither generation 3 nor the live host has a file /usr/bin/tree", "files and kernel parameters only", "packages, users"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want one saying %q", err, want)
		}
	}
}

// Paths and keys are a filter: only those are considered, and with
// --delete-added only the added files among the named paths are deleted.
func TestRevertFilterNarrows(t *testing.T) {
	h, _ := setupChanged(t)
	whole := h.revert(t, v1alpha1.RevertRequest{To: 0, DryRun: true, DeleteAdded: true}, &prompts{}).Plan
	if whole.Filtered {
		t.Error("a revert of everything is marked as filtered")
	}
	if c := change(t, whole, "File//etc/added.conf"); c.Skip != "" {
		t.Errorf("added.conf = %+v, want it to be deleted by --delete-added", c)
	}

	byPath := h.revert(t, v1alpha1.RevertRequest{To: 0, DryRun: true, DeleteAdded: true, Paths: []string{"/etc/hosts"}}, &prompts{}).Plan
	if !byPath.Filtered || len(byPath.Changes) != 1 || byPath.Changes[0].ID != "File//etc/hosts" {
		t.Errorf("a named path: filtered %v, changes %+v, want /etc/hosts alone", byPath.Filtered, byPath.Changes)
	}
	added := h.revert(t, v1alpha1.RevertRequest{To: 0, DryRun: true, DeleteAdded: true, Paths: []string{"/etc/added.conf"}}, &prompts{}).Plan
	if len(added.Changes) != 1 || added.Changes[0].Op != v1alpha1.OpDelete || added.Changes[0].Skip != "" {
		t.Errorf("a named added file: %+v, want it deleted and nothing else", added.Changes)
	}
}

// When the host finds, right after restarting the SSH server, that it no
// longer listens where the target connects, it undoes the trial itself: the
// engine does not wait for a fresh login, records the trial as undone and
// says the host did it.
func TestRevertTrialUndoneByTheHostItself(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.services["ssh"] = "/usr/lib/systemd/system/ssh.service"
	host.set("/etc/ssh/sshd_config", "PermitRootLogin no\n", "0644")
	discoverSim(t, h)
	host.set("/etc/ssh/sshd_config", "PermitRootLogin yes\n", "0644")
	discoverSim(t, h)
	host.listenLost = true
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, Trial: v1alpha1.TrialOn, Reloads: []string{"sshd"}}, &prompts{approve: true, keep: true})
	tr := resp.Trial
	if tr == nil || !tr.UndoneByHost || tr.Outcome != v1alpha1.TrialUndone || tr.LoginError != nil || tr.UndoError != nil {
		t.Fatalf("trial = %+v, want undone by the host with no login error", tr)
	}
	if resp.After == nil {
		t.Error("no pass followed the host's undo")
	}
	if got, _ := host.get("/etc/ssh/sshd_config"); string(got.content) != "PermitRootLogin yes\n" {
		t.Errorf("the host's file after its own undo: %q", got.content)
	}
	hist, _ := h.eng.History(t.Context(), "web-07", false)
	last := hist.Generations[len(hist.Generations)-1]
	if last.Trial == nil || last.Trial.Outcome != store.TrialUndone {
		t.Errorf("last generation = %+v, want the trial recorded as undone", last)
	}
}

// When the host's own undo fails, its timer is already stopped: the response
// says that nothing will undo the change on its own.
func TestRevertTrialHostUndoFailedSaysNoTimer(t *testing.T) {
	h, host, _ := newRevertHarness(t)
	host.services["ssh"] = "/usr/lib/systemd/system/ssh.service"
	host.set("/etc/ssh/sshd_config", "PermitRootLogin no\n", "0644")
	discoverSim(t, h)
	host.set("/etc/ssh/sshd_config", "PermitRootLogin yes\n", "0644")
	discoverSim(t, h)
	host.listenLost = true
	host.undoFails = true
	resp := h.revert(t, v1alpha1.RevertRequest{To: 0, Trial: v1alpha1.TrialOn, Reloads: []string{"sshd"}}, &prompts{approve: true, keep: true})
	tr := resp.Trial
	if tr == nil || !tr.NoTimer || tr.UndoneByHost || tr.Outcome != v1alpha1.TrialPending || tr.UndoError == nil {
		t.Fatalf("trial = %+v, want pending with no timer and the undo's error", tr)
	}
}

// The texts the engine recognises as the host's own undo are those of the
// write script.
func TestListenReasonsAreTheScriptsTexts(t *testing.T) {
	script, err := os.ReadFile("../writestep/write.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{reasonListenUndone, reasonListenUndoFailed} {
		if !strings.Contains(string(script), "'"+r+"'") {
			t.Errorf("write.sh does not hold the reason %q", r)
		}
	}
	if !strings.Contains(string(script), "and "+undoTimerStopped+"\"") {
		t.Errorf("write.sh does not say %q when the undo failed", undoTimerStopped)
	}
}

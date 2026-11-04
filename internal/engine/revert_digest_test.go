// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/targets"
)

// preview returns the digest of a dry run.
func (h *harness) preview(t *testing.T, req v1alpha1.RevertRequest) string {
	t.Helper()
	req.DryRun = true
	resp := h.revert(t, req, &prompts{})
	if !v1alpha1.ValidPlanDigest(resp.Plan.PlanDigest) {
		t.Fatalf("plan digest %q is not in the form hmac-sha256:<64 hex digits>", resp.Plan.PlanDigest)
	}
	return resp.Plan.PlanDigest
}

// revertWith runs a revert that may fail, with the digest of an approved
// plan.
func (h *harness) revertWith(t *testing.T, req v1alpha1.RevertRequest, p RevertPrompter) (*v1alpha1.RevertResponse, error) {
	t.Helper()
	req.Name = "web-07"
	if req.Content == "" {
		req.Content = v1alpha1.ContentSafe
	}
	return h.eng.Revert(t.Context(), RevertInput{Targets: []targets.Target{revertTarget()}, Request: req}, p)
}

// Two previews of an unchanged host have the same digest, whatever the
// request asks to see, and the order in which paths are named.
func TestPlanDigestIsStable(t *testing.T) {
	h, _ := setupChanged(t)
	d := h.preview(t, v1alpha1.RevertRequest{To: 0})
	if again := h.preview(t, v1alpha1.RevertRequest{To: 0}); again != d {
		t.Errorf("digest moved between two previews of an unchanged host: %s, then %s", d, again)
	}
	for _, mode := range []v1alpha1.ContentMode{v1alpha1.ContentNone, v1alpha1.ContentSafe, v1alpha1.ContentAll} {
		if got := h.preview(t, v1alpha1.RevertRequest{To: 0, Content: mode}); got != d {
			t.Errorf("content mode %q moves the digest: %s, want %s", mode, got, d)
		}
	}
	a := h.preview(t, v1alpha1.RevertRequest{To: 0, Paths: []string{"/etc/hosts", "/etc/motd"}})
	b := h.preview(t, v1alpha1.RevertRequest{To: 0, Paths: []string{"/etc/motd", "/etc/hosts"}})
	if a != b {
		t.Errorf("the order of the paths moves the digest: %s, %s", a, b)
	}
	if a == d {
		t.Error("a revert of two files has the digest of the whole revert")
	}
}

// What the revert does not touch cannot move the digest, however much it
// changes on the host, and a recorded pass in between changes nothing.
func TestPlanDigestIgnoresUnrelatedChanges(t *testing.T) {
	h, host := setupChanged(t)
	whole := h.preview(t, v1alpha1.RevertRequest{To: 0})
	one := h.preview(t, v1alpha1.RevertRequest{To: 0, Paths: []string{"/etc/hosts"}})

	// A service appears, a kernel parameter is set, and a file that the
	// revert keeps (added since generation 0) changes: none is reverted.
	host.services["cron"] = "/usr/lib/systemd/system/cron.service"
	host.sysctls["vm.swappiness"] = "10"
	host.set("/etc/added.conf", "added later, and edited\n", "0600")
	discoverSim(t, h)
	if got := h.preview(t, v1alpha1.RevertRequest{To: 0}); got != whole {
		t.Errorf("unrelated changes moved the digest of the whole revert: %s, want %s", got, whole)
	}

	// A file outside the paths named changes, and a new generation is
	// recorded.
	host.set("/etc/motd", "another welcome\n", "0644")
	discoverSim(t, h)
	if got := h.preview(t, v1alpha1.RevertRequest{To: 0, Paths: []string{"/etc/hosts"}}); got != one {
		t.Errorf("a file outside the plan moved its digest: %s, want %s", got, one)
	}
}

// Whatever the revert would do differently changes the digest.
func TestPlanDigestFollowsThePlan(t *testing.T) {
	h, host := setupChanged(t)
	host.services["cron"] = "/usr/lib/systemd/system/cron.service"
	discoverSim(t, h)
	base := h.preview(t, v1alpha1.RevertRequest{To: 0})
	seen := map[string]string{base: "the plan"}
	distinct := func(what, d string) {
		t.Helper()
		if prev, dup := seen[d]; dup {
			t.Errorf("%s has the digest of %s", what, prev)
		}
		seen[d] = what
	}
	distinct("--delete-added", h.preview(t, v1alpha1.RevertRequest{To: 0, DeleteAdded: true}))
	distinct("--trial", h.preview(t, v1alpha1.RevertRequest{To: 0, Trial: v1alpha1.TrialOn}))
	distinct("--trial 7m", h.preview(t, v1alpha1.RevertRequest{To: 0, Trial: v1alpha1.TrialOn, TrialWindow: "7m"}))
	distinct("one file", h.preview(t, v1alpha1.RevertRequest{To: 0, Paths: []string{"/etc/hosts"}}))
	distinct("--reload", h.preview(t, v1alpha1.RevertRequest{To: 0, Reloads: []string{"cron"}}))
	distinct("another generation", h.preview(t, v1alpha1.RevertRequest{To: 1}))

	// The live content of a file in the plan.
	host.set("/etc/hosts", "127.0.0.1 localhost\n10.0.0.9 evil\n10.0.0.10 worse\n", "0644")
	distinct("another live content", h.preview(t, v1alpha1.RevertRequest{To: 0}))
	// Its mode and owner.
	host.set("/etc/hosts", "127.0.0.1 localhost\n10.0.0.9 evil\n10.0.0.10 worse\n", "0666")
	distinct("another live mode", h.preview(t, v1alpha1.RevertRequest{To: 0}))
	// A file that the revert would create is created some other way.
	host.set("/etc/motd", "welcome back\n", "0644")
	distinct("another file to create", h.preview(t, v1alpha1.RevertRequest{To: 0}))
}

// A different store key gives a different digest for the same plan: the
// digest is keyed, so it says nothing that a guess at a file's content
// could be checked against.
func TestPlanDigestIsKeyed(t *testing.T) {
	h1, _ := setupChanged(t)
	h2, _ := setupChanged(t)
	if a, b := h1.preview(t, v1alpha1.RevertRequest{To: 0}), h2.preview(t, v1alpha1.RevertRequest{To: 0}); a == b {
		t.Errorf("two stores with their own keys have the same digest %s", a)
	}
}

// The digest's input holds a file's content only as the keyed hash its
// record carries, and nothing of a file the revert does not write.
func TestPlanDigestInputHoldsNoPlainContent(t *testing.T) {
	status := map[string]any{
		"sha256Mac": "hmac-sha256:" + strings.Repeat("c", 64),
		"sha256":    sum("token=first-secret\n"),
		"content":   "token=first-secret\n",
		"owner":     "root", "group": "root", "mode": "0600",
	}
	raw, err := json.Marshal(&digestFile{Before: digestStateOf(status), After: digestStateOf(status), Blob: "hmac-sha256:" + strings.Repeat("d", 64)})
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"first-secret", sum("token=first-secret\n")} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("the digest's input holds %q:\n%s", leak, raw)
		}
	}
	if !strings.Contains(string(raw), strings.Repeat("c", 64)) {
		t.Errorf("the digest's input lacks the keyed hash of the content:\n%s", raw)
	}
}

// A digest that is not the plan's writes nothing, shows the new plan and
// fails with ConfirmationRequired; the new digest then approves it.
func TestExpectPlanMismatchWritesNothing(t *testing.T) {
	h, host := setupChanged(t)
	old := h.preview(t, v1alpha1.RevertRequest{To: 0})
	host.set("/etc/hosts", "127.0.0.1 localhost\n10.0.0.9 evil\n10.0.0.10 worse\n", "0644")

	p := &prompts{approve: true}
	resp, err := h.revertWith(t, v1alpha1.RevertRequest{To: 0, ExpectPlan: old}, p)
	if v1alpha1.ReasonOf(err) != v1alpha1.ReasonConfirmationRequired || !strings.Contains(err.Error(), "changed since it was approved") {
		t.Fatalf("err = %v, want ConfirmationRequired: the plan changed", err)
	}
	if resp == nil || resp.Plan == nil || resp.Plan.PlanDigest == "" || resp.Plan.PlanDigest == old {
		t.Fatalf("response %+v: want the new plan, with its own digest", resp)
	}
	if got := change(t, resp.Plan, "File//etc/hosts"); !strings.Contains(got.Content.Unified, "-10.0.0.10 worse") {
		t.Errorf("the plan shown does not show the new live content: %+v", got.Content)
	}
	if len(p.plans) != 0 || resp.Written || len(host.calls("write")) != 0 {
		t.Errorf("asked %d times, written %v, %d write steps: want nothing", len(p.plans), resp.Written, len(host.calls("write")))
	}
	hist, _ := h.eng.History(t.Context(), "web-07", false)
	for _, g := range hist.Generations {
		if g.Trigger == "revert" {
			t.Errorf("generation %d is a revert, but nothing was approved", g.Seq)
		}
	}
	if got, _ := host.get("/etc/hosts"); !strings.Contains(string(got.content), "worse") {
		t.Errorf("the file was written: %q", got.content)
	}

	// The new digest approves the new plan, without a question to the
	// person, and the generation records how.
	resp, err = h.revertWith(t, v1alpha1.RevertRequest{To: 0, ExpectPlan: resp.Plan.PlanDigest}, &prompts{approve: true})
	if err != nil {
		t.Fatalf("Revert with the new digest: %v", err)
	}
	if !resp.Written || resp.Status != "complete" || resp.Approval != v1alpha1.ApprovalExpectPlan {
		t.Fatalf("written %v, status %s, approval %q: want applied, approved by the digest", resp.Written, resp.Status, resp.Approval)
	}
	if got, _ := host.get("/etc/hosts"); string(got.content) != "127.0.0.1 localhost\n" {
		t.Errorf("hosts = %q, want generation 0's", got.content)
	}
	g, err := h.store.Generation(t.Context(), "web-07", *resp.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if g.Approval != "expect-plan" {
		t.Errorf("the generation records approval %q, want expect-plan", g.Approval)
	}
	hist, _ = h.eng.History(t.Context(), "web-07", false)
	if line := hist.Generations[*resp.Generation]; line.Approval != "expect-plan" || !strings.Contains(line.Summary, "approved: --expect-plan") {
		t.Errorf("history line = %+v", line)
	}
}

// A digest that matches approves the plan as it was shown, and the file
// check just before each write still refuses a file changed during the run.
func TestExpectPlanMatchApplies(t *testing.T) {
	h, host := setupChanged(t)
	d := h.preview(t, v1alpha1.RevertRequest{To: 0})
	host.set("/etc/unrelated", "something else\n", "0644")
	host.services["cron"] = "/usr/lib/systemd/system/cron.service"
	host.beforeWrite = func(h *simHost) {
		h.mu.Lock()
		h.files["/etc/hosts"] = simFile{content: []byte("edited during the run\n"), mode: "0644", owner: "root", group: "root"}
		h.mu.Unlock()
	}
	p := &prompts{approve: true}
	resp, err := h.revertWith(t, v1alpha1.RevertRequest{To: 0, ExpectPlan: d}, p)
	if err != nil {
		t.Fatalf("Revert: %v", err)
	}
	if len(p.plans) != 1 || !resp.Written || resp.Approval != v1alpha1.ApprovalExpectPlan {
		t.Fatalf("asked %d, written %v, approval %q", len(p.plans), resp.Written, resp.Approval)
	}
	if c := change(t, resp.Plan, "File//etc/hosts"); c.Result != v1alpha1.ResultSkipped || c.Reason != v1alpha1.ReasonChangedSincePreview {
		t.Errorf("hosts = %s (%s), want refused as changed since the preview", c.Result, c.Reason)
	}
	if resp.Status != "partial" {
		t.Errorf("status %s, want partial", resp.Status)
	}
	if got, _ := host.get("/etc/motd"); string(got.content) != "welcome\n" {
		t.Error("the other files were not written")
	}
}

// With nothing left to revert, a digest from earlier is not an error.
func TestExpectPlanNothingLeftToRevert(t *testing.T) {
	h, host := setupChanged(t)
	d := h.preview(t, v1alpha1.RevertRequest{To: 0})
	h.revert(t, v1alpha1.RevertRequest{To: 0}, &prompts{approve: true})
	resp, err := h.revertWith(t, v1alpha1.RevertRequest{To: 0, ExpectPlan: d}, &prompts{})
	if err != nil {
		t.Fatalf("Revert: %v", err)
	}
	if resp.Plan.Pending() != 0 || resp.Written || len(host.calls("write")) != 1 {
		t.Errorf("pending %d, written %v, %d write steps: want nothing more done", resp.Plan.Pending(), resp.Written, len(host.calls("write")))
	}
}

// A digest is checked before the host is read, and a prompter cannot claim
// the approval of a digest that was not given.
func TestExpectPlanChecks(t *testing.T) {
	h, host := setupChanged(t)
	for _, bad := range []string{"not-a-digest", "hmac-sha256:abc", strings.ToUpper("hmac-sha256:" + strings.Repeat("a", 64))} {
		if _, err := h.revertWith(t, v1alpha1.RevertRequest{To: 0, ExpectPlan: bad}, &prompts{}); v1alpha1.ReasonOf(APIError(err)) != v1alpha1.ReasonInvalid {
			t.Errorf("digest %q: err = %v, want invalid", bad, err)
		}
	}
	_, err := h.revertWith(t, v1alpha1.RevertRequest{To: 0}, claimsExpectPlan{})
	if err == nil || !strings.Contains(err.Error(), "without the digest") || len(host.calls("write")) != 0 {
		t.Errorf("err = %v, %d write steps: want a refusal before writing", err, len(host.calls("write")))
	}
}

// claimsExpectPlan approves as if a digest had been given.
type claimsExpectPlan struct{}

func (claimsExpectPlan) ApproveRevert(context.Context, *v1alpha1.RevertPlan) (string, error) {
	return v1alpha1.ApprovalExpectPlan, nil
}

func (claimsExpectPlan) KeepTrial(context.Context, *v1alpha1.TrialStatus) (string, error) {
	return "", nil
}

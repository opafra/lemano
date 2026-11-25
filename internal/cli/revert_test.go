// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
)

// runInput runs the CLI with stdin, as a terminal or not.
func runInput(t *testing.T, fc *fakeClient, stdin string, tty bool, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), args, Options{
		Version: "v9", Stdout: &stdout, Stderr: &stderr,
		Stdin: strings.NewReader(stdin), StdinIsTerminal: func() bool { return tty },
		Getenv:    func(string) string { return "" },
		NewClient: func(client.Options) (client.Interface, error) { return fc, nil },
	})
	return code, stdout.String(), stderr.String()
}

// samplePlanDigest and otherPlanDigest are two plan digests.
const (
	samplePlanDigest = "hmac-sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	otherPlanDigest  = "hmac-sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func samplePlan() *v1alpha1.RevertPlan {
	return &v1alpha1.RevertPlan{
		Target: "web-07", To: 3, Live: 5, Privilege: "root", PlanDigest: samplePlanDigest,
		Changes: []v1alpha1.RevertChange{
			{ID: "File//etc/hosts", Op: v1alpha1.OpUpdate, ContentChanged: true, Content: &v1alpha1.ContentChange{
				Unified: "@@ -1,2 +1 @@\n 127.0.0.1 localhost\n-10.0.0.9 evil\n", Removed: 1,
			}},
			{ID: "File//etc/app/secret.conf", Op: v1alpha1.OpUpdate, ContentChanged: true,
				Content: &v1alpha1.ContentChange{Reason: v1alpha1.ContentNotShownRestricted},
				Fields:  []v1alpha1.FieldChange{{Path: "/status/mode", Op: v1alpha1.FieldReplace, From: []byte(`"0640"`), To: []byte(`"0600"`)}}},
			{ID: "File//etc/added.conf", Op: v1alpha1.OpDelete, Skip: v1alpha1.SkipAdded},
			{ID: "Sysctl/net.ipv4.ip_forward", Op: v1alpha1.OpUpdate,
				Live: &v1alpha1.ValueChange{From: "1", To: "0"}, Persisted: &v1alpha1.ValueChange{From: "1", To: "0"},
				Sources: []string{"/etc/sysctl.d/90-forward.conf"}},
		},
		NotReverted: []v1alpha1.KindNotReverted{{Kind: "Package", Changed: 2}},
	}
}

// revertingClient approves through the prompter and applies every change,
// except those named stale.
func revertingClient(t *testing.T, got *v1alpha1.RevertRequest, stale ...string) *fakeClient {
	return &fakeClient{t: t, revert: func(ctx context.Context, r v1alpha1.RevertRequest, p client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
		*got = r
		plan := samplePlan()
		resp := &v1alpha1.RevertResponse{Plan: plan}
		if r.DryRun {
			return resp, nil
		}
		approval, err := p.ApproveRevert(ctx, plan)
		if err != nil {
			return resp, err
		}
		if approval == "" {
			resp.Cancelled = true
			return resp, nil
		}
		resp.Written, resp.Status, resp.Approval = true, "complete", approval
		for i := range plan.Changes {
			c := &plan.Changes[i]
			switch {
			case c.Skip != "":
				c.Result = v1alpha1.ResultSkipped
			case strings.Contains(strings.Join(stale, " "), c.ID):
				c.Result, c.Reason = v1alpha1.ResultSkipped, v1alpha1.ReasonChangedSincePreview
				resp.Status = "partial"
			default:
				c.Result = v1alpha1.ResultApplied
			}
		}
		seq, after := int64(6), int64(7)
		resp.Generation = &seq
		resp.After = &v1alpha1.DiscoverResult{Target: "web-07", Generation: &after}
		return resp, nil
	}}
}

func TestRevertPrompt(t *testing.T) {
	for _, tt := range []struct {
		answer string
		code   int
	}{{"yes\n", ExitOK}, {"y\n", ExitError}, {"YES\n", ExitError}, {"", ExitError}} {
		var got v1alpha1.RevertRequest
		code, stdout, stderr := runInput(t, revertingClient(t, &got), tt.answer, true, "revert", "web-07", "--to", "3")
		if code != tt.code {
			t.Errorf("answer %q: exit %d, want %d; stderr %s", tt.answer, code, tt.code, stderr)
		}
		if !strings.Contains(stdout, revertQuestion+"\n  Enter a value: ") {
			t.Errorf("answer %q: the question is missing:\n%s", tt.answer, stdout)
		}
		if tt.code == ExitError && !strings.Contains(stderr, "revert cancelled") {
			t.Errorf("answer %q: stderr %q, want cancelled", tt.answer, stderr)
		}
		// The client is told how the revert was approved, and the result
		// says it.
		if typed := strings.Contains(stdout, "Approved: yes typed at a terminal.\n"); typed != (tt.code == ExitOK) {
			t.Errorf("answer %q: approval line present %v:\n%s", tt.answer, typed, stdout)
		}
	}
}

// How a revert was approved reaches the client: a typed yes is "typed",
// the flag is "auto-approve", and nothing else is taken for either.
func TestRevertApprovalMethod(t *testing.T) {
	var got v1alpha1.RevertRequest
	_, stdout, _ := runInput(t, revertingClient(t, &got), "yes\n", true, "revert", "web-07", "--to", "3")
	if strings.Contains(stdout, "--auto-approve") || !strings.Contains(stdout, "Approved: yes typed at a terminal.\n") {
		t.Errorf("typed yes:\n%s", stdout)
	}
	_, stdout, _ = runInput(t, revertingClient(t, &got), "", false, "revert", "web-07", "--to", "3", "--auto-approve")
	if strings.Contains(stdout, "typed") || !strings.Contains(stdout, "Approved: --auto-approve.\n") {
		t.Errorf("--auto-approve:\n%s", stdout)
	}
	// With a terminal, the flag still wins and nothing is asked.
	_, stdout, _ = runInput(t, revertingClient(t, &got), "yes\n", true, "revert", "web-07", "--to", "3", "--auto-approve")
	if strings.Contains(stdout, "Enter a value") || !strings.Contains(stdout, "Approved: --auto-approve.\n") {
		t.Errorf("--auto-approve at a terminal:\n%s", stdout)
	}
}

func TestRevertPreview(t *testing.T) {
	var got v1alpha1.RevertRequest
	code, stdout, _ := runInput(t, revertingClient(t, &got), "", false, "revert", "web-07", "--to", "3", "--dry-run")
	if code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{
		"web-07: revert to generation 3 (live state read just now, generation 5)",
		"  ~ /etc/hosts\n      ~ content changes\n        --- /etc/hosts (live)\n        +++ /etc/hosts (generation 3)\n",
		"        -10.0.0.9 evil\n",
		"  ~ /etc/app/secret.conf\n      ~ status.mode: \"0640\" -> \"0600\"\n      ~ content changes (not shown: the file may hold secrets, it is not world-readable)\n",
		"  ! /etc/added.conf: not reverted: added since that generation; kept (delete it with --delete-added)\n",
		"      ~ live: \"1\" -> \"0\" (set with sysctl -w)\n      ~ at boot: \"1\" -> \"0\" (by reverting /etc/sysctl.d/90-forward.conf)\n",
		"Other kinds that differ, not reverted by this command:\n  Package: 0 added, 0 removed, 2 changed since generation 3\n",
		"Plan: 3 to revert, 1 not reverted, as root.\nPlan digest: " + samplePlanDigest + "\n",
		"Dry run: nothing was written.\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the preview lacks %q:\n%s", want, stdout)
		}
	}
	if got.Content != v1alpha1.ContentSafe || !got.DryRun {
		t.Errorf("request = %+v, want safe content and a dry run", got)
	}
}

func TestRevertFlags(t *testing.T) {
	var got v1alpha1.RevertRequest
	code, _, stderr := runInput(t, revertingClient(t, &got), "", false, "revert", "web-07", "--to", "3", "/etc/hosts",
		"--sysctl", "vm.swappiness", "--reload", "sshd", "--trial=5m", "--show-secrets", "--auto-approve", "--auto-confirm", "--delete-added")
	if code != ExitOK {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got.To != 3 || len(got.Paths) != 1 || got.Paths[0] != "/etc/hosts" || got.SysctlKeys[0] != "vm.swappiness" ||
		got.Reloads[0] != "sshd" || got.Trial != v1alpha1.TrialOn || got.TrialWindow != "5m" ||
		got.Content != v1alpha1.ContentAll || !got.DeleteAdded {
		t.Errorf("request = %+v", got)
	}
	for _, args := range [][]string{
		{"revert", "web-07"},
		{"revert", "web-07", "--to", "3", "--trial", "--no-trial", "--auto-approve"},
		{"revert", "web-07", "--to", "3", "--auto-approve", "--expect-plan", samplePlanDigest},
		{"revert", "web-07", "--to", "3", "--expect-plan", "not-a-digest"},
		{"revert", "web-07", "--to", "3", "--expect-plan", strings.ToUpper(samplePlanDigest)},
		{"revert", "web-07", "--to", "3", "--dry-run", "--no-content", "--show-secrets"},
		{"revert", "web-07", "--to", "3", "--dry-run", "--show-content"},
	} {
		if code, _, _ := runInput(t, &fakeClient{t: t}, "", true, args...); code != ExitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, ExitUsage)
		}
	}
}

func TestRevertResultsAndExitCodes(t *testing.T) {
	var got v1alpha1.RevertRequest
	code, stdout, _ := runInput(t, revertingClient(t, &got, "File//etc/hosts"), "", false, "revert", "web-07", "--to", "3", "--auto-approve")
	if code != ExitPartial {
		t.Errorf("exit %d, want %d for a file changed since the preview", code, ExitPartial)
	}
	for _, want := range []string{
		"  skipped  /etc/hosts: changed since the preview\n",
		"  applied  /etc/app/secret.conf\n",
		"  applied  net.ipv4.ip_forward (sysctl -w)\n",
		"Recorded as generation 6 (partial): reverted to 3.\n",
		"The pass after it recorded generation 7.\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the results lack %q:\n%s", want, stdout)
		}
	}
}

func TestRevertTrialOutcomes(t *testing.T) {
	expires := time.Date(2026, 10, 27, 15, 0, 0, 0, time.UTC)
	trialClient := func(loginFails bool) *fakeClient {
		return &fakeClient{t: t, revert: func(ctx context.Context, _ v1alpha1.RevertRequest, p client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
			plan := samplePlan()
			plan.Trial = &v1alpha1.TrialPlan{Window: "10m0s"}
			approval, err := p.ApproveRevert(ctx, plan)
			if err != nil || approval == "" {
				return &v1alpha1.RevertResponse{Plan: plan, Cancelled: approval == ""}, err
			}
			seq := int64(6)
			resp := &v1alpha1.RevertResponse{Plan: plan, Written: true, Status: "complete", Generation: &seq, Approval: approval,
				Trial: &v1alpha1.TrialStatus{ID: "t1", Window: "10m0s", ExpiresAt: expires, Outcome: v1alpha1.TrialPending}}
			if loginFails {
				resp.Trial.LoginError = &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "connection refused"}
				return resp, nil
			}
			keep, err := p.KeepTrial(ctx, resp.Trial)
			if keep != "" {
				resp.Trial.Outcome, resp.Trial.Approval = v1alpha1.TrialConfirmed, keep
			}
			return resp, err
		}}
	}
	code, stdout, _ := runInput(t, trialClient(false), "yes\nyes\n", true, "revert", "web-07", "--to", "3")
	if code != ExitOK || !strings.Contains(stdout, keepQuestion) ||
		!strings.Contains(stdout, "Approved: yes typed at a terminal.\n") ||
		!strings.Contains(stdout, "Trial confirmed (yes typed at a terminal)") {
		t.Errorf("kept: exit %d\n%s", code, stdout)
	}
	// The flags answer the questions: the client is told which method
	// approved the revert and which kept the trial.
	code, stdout, _ = runInput(t, trialClient(false), "", false, "revert", "web-07", "--to", "3", "--auto-approve", "--auto-confirm")
	if code != ExitOK || strings.Contains(stdout, "typed") ||
		!strings.Contains(stdout, "Approved: --auto-approve.\n") || !strings.Contains(stdout, "Trial confirmed (--auto-confirm)") {
		t.Errorf("flags: exit %d\n%s", code, stdout)
	}
	code, stdout, _ = runInput(t, trialClient(false), "yes\n", true, "revert", "web-07", "--to", "3", "--auto-confirm")
	if code != ExitOK || !strings.Contains(stdout, "Approved: yes typed at a terminal.\n") || !strings.Contains(stdout, "Trial confirmed (--auto-confirm)") {
		t.Errorf("typed revert, --auto-confirm: exit %d\n%s", code, stdout)
	}
	code, _, stderr := runInput(t, trialClient(false), "yes\nno\n", true, "revert", "web-07", "--to", "3")
	if code != ExitError || !strings.Contains(stderr, "not kept") {
		t.Errorf("not kept: exit %d, %s", code, stderr)
	}
	code, _, _ = runInput(t, trialClient(true), "yes\n", true, "revert", "web-07", "--to", "3")
	if code != ExitConnection {
		t.Errorf("login failed: exit %d, want %d", code, ExitConnection)
	}
	// Without a terminal, a trial needs --auto-confirm.
	code, _, stderr = runInput(t, trialClient(false), "", false, "revert", "web-07", "--to", "3", "--auto-approve")
	if code != ExitUsage || !strings.Contains(stderr, "--auto-confirm") {
		t.Errorf("trial without a terminal: exit %d, %s", code, stderr)
	}
}

// --expect-plan is the approval of a plan that was shown: nothing is
// asked, with or without a terminal, and the client is told how it was
// approved and which digest was given.
func TestRevertExpectPlanApproves(t *testing.T) {
	for _, tt := range []struct {
		name string
		tty  bool
		args []string
	}{
		{"no terminal", false, nil},
		{"terminal", true, nil},
		{"json", false, []string{"-o", "json"}},
		{"json at a terminal", true, []string{"-o", "json"}},
	} {
		var got v1alpha1.RevertRequest
		args := append([]string{"revert", "web-07", "--to", "3", "--expect-plan", samplePlanDigest, "--no-trial"}, tt.args...)
		code, stdout, stderr := runInput(t, revertingClient(t, &got), "no\n", tt.tty, args...)
		if code != ExitOK {
			t.Errorf("%s: exit %d, stderr %s", tt.name, code, stderr)
		}
		if got.ExpectPlan != samplePlanDigest || got.DryRun {
			t.Errorf("%s: request = %+v, want the digest and no dry run", tt.name, got)
		}
		if strings.Contains(stdout, "Enter a value") {
			t.Errorf("%s: a question was asked:\n%s", tt.name, stdout)
		}
		if len(tt.args) == 0 && !strings.Contains(stdout, "Approved: --expect-plan (the plan shown earlier, unchanged).\n") {
			t.Errorf("%s: approval line missing:\n%s", tt.name, stdout)
		}
		if len(tt.args) > 0 && !strings.Contains(stdout, `"approval": "expect-plan"`) {
			t.Errorf("%s: JSON lacks the approval:\n%s", tt.name, stdout)
		}
	}
}

// A run given a digest that is not the plan's writes nothing, shows the
// new plan and exits 9 with the command that approves it, in place of the
// digest that was given.
func TestRevertExpectPlanMismatch(t *testing.T) {
	changed := &fakeClient{t: t, revert: func(context.Context, v1alpha1.RevertRequest, client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
		p := samplePlan()
		p.PlanDigest = otherPlanDigest
		return &v1alpha1.RevertResponse{Plan: p}, &v1alpha1.Error{
			Reason: v1alpha1.ReasonConfirmationRequired, Target: "web-07",
			Message: "the plan of the revert of web-07 to generation 3 changed since it was approved: nothing was written",
		}
	}}
	code, stdout, stderr := runInput(t, changed, "", false, "revert", "web-07", "--to", "3", "--expect-plan", samplePlanDigest, "/etc/my file")
	if code != ExitConfirmation {
		t.Fatalf("exit %d, want 9; stderr %s", code, stderr)
	}
	for _, want := range []string{"revert to generation 3", "-10.0.0.9 evil", "Plan digest: " + otherPlanDigest + "\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "Recorded as generation") || strings.Contains(stdout, "Results:") {
		t.Errorf("something was written:\n%s", stdout)
	}
	wantCmd := "lemano revert web-07 --to 3 '/etc/my file' --expect-plan " + otherPlanDigest
	if !strings.Contains(stderr, "changed since it was approved") || !strings.Contains(stderr, wantCmd) ||
		strings.Contains(stderr, samplePlanDigest) || !strings.Contains(stderr, "only if it is unchanged") {
		t.Errorf("stderr:\n%s", stderr)
	}
	// The same in JSON, with the equals form of the flag.
	code, stdout, stderr = runInput(t, changed, "", false, "revert", "web-07", "--to", "3", "--expect-plan="+samplePlanDigest, "-o", "json")
	d := parseErrorDoc(t, stderr)
	if code != 9 || !strings.Contains(stdout, `"planDigest": "`+otherPlanDigest+`"`) || d.Error.Reason != "ConfirmationRequired" ||
		!strings.Contains(d.Error.Hint, "lemano revert web-07 --to 3 -o json --expect-plan "+otherPlanDigest) || strings.Contains(d.Error.Hint, samplePlanDigest) {
		t.Errorf("json: exit %d\n%s\n%s", code, stdout, stderr)
	}
}

// A trial without a terminal is still refused before anything is written,
// when the plan is the approved one.
func TestRevertExpectPlanTrialNeedsConfirmation(t *testing.T) {
	trial := &fakeClient{t: t, revert: func(ctx context.Context, _ v1alpha1.RevertRequest, p client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
		plan := samplePlan()
		plan.Trial = &v1alpha1.TrialPlan{Window: "10m0s"}
		_, err := p.ApproveRevert(ctx, plan)
		return &v1alpha1.RevertResponse{Plan: plan}, err
	}}
	code, _, stderr := runInput(t, trial, "", false, "revert", "web-07", "--to", "3", "--expect-plan", samplePlanDigest)
	if code != ExitUsage || !strings.Contains(stderr, "--auto-confirm") {
		t.Errorf("exit %d, %s", code, stderr)
	}
}

// A filtered plan says so in its header.
func TestRevertPlanTextFilteredHeader(t *testing.T) {
	var b strings.Builder
	printRevertPlan(&b, &v1alpha1.RevertPlan{Target: "web-07", To: 3, Live: 5, Privilege: "root", Filtered: true, Changes: []v1alpha1.RevertChange{}})
	if !strings.Contains(b.String(), "Only the paths and keys you named are considered.\n") {
		t.Errorf("the header lacks the filter line:\n%s", b.String())
	}
	b.Reset()
	printRevertPlan(&b, &v1alpha1.RevertPlan{Target: "web-07", To: 3, Live: 5, Privilege: "root", Changes: []v1alpha1.RevertChange{}})
	if strings.Contains(b.String(), "Only the paths") {
		t.Errorf("an unfiltered plan has the filter line:\n%s", b.String())
	}
}

// The reload of ufw is named as the command that does it, and a ufw file
// written while ufw is off says when its rules apply.
func TestRevertPlanNamesTheUfwReload(t *testing.T) {
	var b strings.Builder
	printRevertPlan(&b, &v1alpha1.RevertPlan{Target: "web-07", To: 3, Live: 5, Privilege: "root", Changes: []v1alpha1.RevertChange{
		{ID: "File//etc/ufw/user.rules", Op: v1alpha1.OpUpdate, Note: "ufw is not enabled: these rules apply when it is enabled"},
		{ID: "Service/ufw", Op: v1alpha1.OpReload},
		{ID: "Service/nginx", Op: v1alpha1.OpReload},
	}})
	for _, want := range []string{"  ~ ufw (ufw reload)\n", "  ~ nginx.service (reload)\n", "      ufw is not enabled: these rules apply when it is enabled\n"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("the plan lacks %q:\n%s", want, b.String())
		}
	}
}

// The trial notice says what a reboot during the window does.
func TestRevertPlanTrialNoticeRebootUndo(t *testing.T) {
	var b strings.Builder
	printRevertPlan(&b, &v1alpha1.RevertPlan{Target: "web-07", To: 3, Live: 5, Privilege: "root",
		Trial: &v1alpha1.TrialPlan{Window: "5m0s"}, Changes: []v1alpha1.RevertChange{}})
	out := b.String()
	if !strings.Contains(out, "it undoes them at boot") || strings.Contains(out, "keeps them") {
		t.Errorf("the trial notice does not describe the undo at boot:\n%s", out)
	}
}

// What is printed after a failed fresh login matches what happened on the
// host.
func TestRevertTrialMessagesMatchTheHost(t *testing.T) {
	expires := time.Date(2026, 10, 27, 15, 0, 0, 0, time.UTC)
	run := func(mod func(*v1alpha1.TrialStatus)) (int, string, string) {
		c := &fakeClient{t: t, revert: func(_ context.Context, _ v1alpha1.RevertRequest, _ client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
			plan := samplePlan()
			plan.Trial = &v1alpha1.TrialPlan{Window: "5m0s"}
			seq := int64(6)
			resp := &v1alpha1.RevertResponse{Plan: plan, Written: true, Status: "complete", Generation: &seq, Approval: v1alpha1.ApprovalAutoApprove,
				Trial: &v1alpha1.TrialStatus{ID: "t1", Window: "5m0s", ExpiresAt: expires, Outcome: v1alpha1.TrialPending}}
			mod(resp.Trial)
			return resp, nil
		}}
		return runInput(t, c, "", false, "revert", "web-07", "--to", "3", "--auto-approve", "--auto-confirm")
	}
	loginErr := &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "connection refused"}

	code, out, errOut := run(func(ts *v1alpha1.TrialStatus) {
		ts.Outcome, ts.UndoneByHost = v1alpha1.TrialUndone, true
	})
	if code == ExitOK || !strings.Contains(out, "The host found that its SSH server no longer listened where this target connects, and undid the changes at once.") ||
		strings.Contains(out, "could not be undone") || !strings.Contains(errOut, "the host undid the changes at once") {
		t.Errorf("undone by the host: exit %d\n%s\n%s", code, out, errOut)
	}

	_, out, errOut = run(func(ts *v1alpha1.TrialStatus) {
		ts.LoginError = loginErr
		ts.UndoError = &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "the undo script failed; the timer was stopped"}
		ts.NoTimer = true
	})
	if !strings.Contains(out, "The host's timer was stopped, so nothing will undo them on its own") || strings.Contains(out, "the host undoes them at") ||
		strings.Contains(errOut, "the host undoes the changes at") {
		t.Errorf("timer stopped:\n%s\n%s", out, errOut)
	}

	_, out, errOut = run(func(ts *v1alpha1.TrialStatus) {
		ts.LoginError = loginErr
		ts.UndoError = &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "connection refused"}
	})
	if !strings.Contains(out, "if the host's timer is still armed it undoes them at") || !strings.Contains(errOut, "if the host's timer is still armed it undoes the changes at") {
		t.Errorf("timer unknown:\n%s\n%s", out, errOut)
	}
}

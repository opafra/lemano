// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
)

// errorDoc is the error object of -o json.
type errorDoc struct {
	FormatVersion string `json:"formatVersion"`
	Error         struct {
		Reason   string `json:"reason"`
		ExitCode int    `json:"exitCode"`
		Message  string `json:"message"`
		Hint     string `json:"hint"`
		Target   string `json:"target"`
	} `json:"error"`
}

func parseErrorDoc(t *testing.T, stderr string) errorDoc {
	t.Helper()
	if strings.Count(stderr, "\n") != 1 || strings.Contains(stderr, "error:") || strings.Contains(stderr, "hint:") {
		t.Fatalf("stderr is not one JSON line:\n%s", stderr)
	}
	var d errorDoc
	if err := json.Unmarshal([]byte(stderr), &d); err != nil {
		t.Fatalf("stderr is not JSON: %v\n%s", err, stderr)
	}
	if d.FormatVersion != "1.0" {
		t.Errorf("formatVersion = %q", d.FormatVersion)
	}
	return d
}

func TestJSONErrorOfAnAPIError(t *testing.T) {
	fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonLockHeld, Message: "web1 is locked by another command", Target: "web1"}
	}}
	code, stdout, stderr := run(t, fc, "target", "show", "web1", "-o", "json")
	if code != ExitLock || stdout != "" {
		t.Fatalf("exit %d, stdout %q", code, stdout)
	}
	d := parseErrorDoc(t, stderr)
	if d.Error.Reason != "LockHeld" || d.Error.ExitCode != 5 || d.Error.Target != "web1" ||
		d.Error.Message != "web1 is locked by another command" || !strings.Contains(d.Error.Hint, "lemano unlock web1 --force") {
		t.Errorf("error = %+v", d.Error)
	}
	// Without -o json: today's text.
	code, _, stderr = run(t, fc, "target", "show", "web1")
	if code != ExitLock || !strings.HasPrefix(stderr, "error: web1 is locked") || !strings.Contains(stderr, "\nhint: ") {
		t.Errorf("text: exit %d, stderr %q", code, stderr)
	}
	// -o yaml keeps the text too.
	if _, _, stderr = run(t, fc, "target", "show", "web1", "-o", "yaml"); !strings.HasPrefix(stderr, "error: ") {
		t.Errorf("yaml: stderr %q", stderr)
	}
}

func TestJSONErrorOfAUsageMistake(t *testing.T) {
	for _, args := range [][]string{
		{"target", "list", "--frobnicate", "-o", "json"}, // cobra fails before the command runs
		{"frobnicate", "-o", "json"},
		{"verify", "--output=json"}, // missing argument
		{"discover", "--parallel", "0", "-ojson"},
	} {
		code, stdout, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage || stdout != "" {
			t.Errorf("%v: exit %d, stdout %q", args, code, stdout)
			continue
		}
		d := parseErrorDoc(t, stderr)
		if d.Error.Reason != "Invalid" || d.Error.ExitCode != 2 || d.Error.Message == "" || !strings.Contains(d.Error.Hint, "lemano --help") {
			t.Errorf("%v: error = %+v", args, d.Error)
		}
	}
}

func TestJSONErrorOfAnExitError(t *testing.T) {
	fc := &fakeClient{t: t, verify: func(r v1alpha1.VerifyRequest) (*v1alpha1.VerifyResult, error) {
		return &v1alpha1.VerifyResult{Target: r.Name, Break: &v1alpha1.ChainBreak{Seq: 3, Kind: "hash", Detail: "x"}}, nil
	}}
	code, stdout, stderr := run(t, fc, "verify", "web-07", "-o", "json")
	if code != ExitIntegrity || !strings.Contains(stdout, `"formatVersion"`) {
		t.Fatalf("exit %d, stdout %q", code, stdout)
	}
	if d := parseErrorDoc(t, stderr); d.Error.Reason != "Integrity" || d.Error.ExitCode != 6 {
		t.Errorf("error = %+v", d.Error)
	}
	// A discover: each target's error is in the document, and standard
	// error holds one object, not a line per target.
	fc = &fakeClient{t: t, discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		return &v1alpha1.DiscoverResponse{Results: []v1alpha1.DiscoverResult{
			{Target: "a", Error: &v1alpha1.Error{Reason: v1alpha1.ReasonLockHeld, Message: "busy"}},
			{Target: "b", Error: &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "no route"}},
		}}, nil
	}}
	code, stdout, stderr = run(t, fc, "discover", "-o", "json")
	if d := parseErrorDoc(t, stderr); code != ExitLock || d.Error.Reason != "LockHeld" || d.Error.ExitCode != 5 || !strings.Contains(stdout, "no route") {
		t.Errorf("several failures: exit %d, error %+v, stdout %s", code, d.Error, stdout)
	}
	fc.discover = func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		return &v1alpha1.DiscoverResponse{Results: []v1alpha1.DiscoverResult{
			{Target: "b", Error: &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "no route"}},
		}}, nil
	}
	code, _, stderr = run(t, fc, "discover", "-o", "json")
	if d := parseErrorDoc(t, stderr); code != ExitConnection || d.Error.Reason != "Unreachable" || d.Error.Target != "b" || d.Error.Message != "b: no route" {
		t.Errorf("one failure: exit %d, error %+v", code, d.Error)
	}
	// --detailed-exitcode's 8 is not a failure: nothing on standard error.
	gen := int64(1)
	fc.discover = func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		return &v1alpha1.DiscoverResponse{Results: []v1alpha1.DiscoverResult{{Target: "b", Generation: &gen}}}, nil
	}
	if code, _, stderr = run(t, fc, "discover", "-o", "json", "--detailed-exitcode"); code != ExitChanged || stderr != "" {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestJSONErrorHasNoSecret(t *testing.T) {
	// The message of an API error never holds a secret; the object adds
	// only what the error already says.
	fc := &fakeClient{t: t, setSecret: func(r v1alpha1.SetSecretRequest) (*v1alpha1.SetSecretResponse, error) {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: "set secret " + r.Name + ": refused"}
	}}
	code, _, stderr := runWith(t, fc, "hunter2-the-value\n", nil, "secret", "set", "lab/pw", "--from-stdin", "-o", "json")
	// secret set has no -o: the flag is a usage mistake, in JSON, and the
	// value read from standard input appears nowhere.
	if code != ExitUsage || strings.Contains(stderr, "hunter2") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	code, _, stderr = runWith(t, fc, "hunter2-the-value\n", nil, "secret", "set", "lab/pw", "--from-stdin")
	if code == 0 || strings.Contains(stderr, "hunter2") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestExitCodeNineIsListed(t *testing.T) {
	code, out, _ := run(t, &fakeClient{t: t}, "--help")
	if code != ExitOK || !strings.Contains(out, "  9    confirmation required") {
		t.Errorf("help lacks exit code 9:\n%s", out)
	}
	if codeFor(v1alpha1.ReasonConfirmationRequired) != ExitConfirmation || ExitConfirmation != 9 {
		t.Errorf("code %d", codeFor(v1alpha1.ReasonConfirmationRequired))
	}
}

// pendingClient answers a revert with a plan that has changes, and
// records what was asked.
func pendingClient(t *testing.T, got *v1alpha1.RevertRequest, calls *int, prompted *bool) *fakeClient {
	return &fakeClient{t: t, revert: func(_ context.Context, r v1alpha1.RevertRequest, p client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
		*calls++
		*got = r
		plan := samplePlan()
		if !r.DryRun {
			*prompted = true
			_, _ = p.ApproveRevert(t.Context(), plan)
		}
		return &v1alpha1.RevertResponse{Plan: plan}, nil
	}}
}

func TestRevertWithoutTerminalShowsThePlanAndFailsWithNine(t *testing.T) {
	var got v1alpha1.RevertRequest
	var calls int
	var prompted bool
	fc := pendingClient(t, &got, &calls, &prompted)
	code, stdout, stderr := runInput(t, fc, "yes\n", false, "revert", "web-07", "--to", "3", "/etc/my file")
	if code != ExitConfirmation {
		t.Fatalf("exit %d, want 9; stderr %s", code, stderr)
	}
	if calls != 1 || !got.DryRun || prompted {
		t.Errorf("calls %d, request %+v, prompted %v: want one dry run, no question", calls, got, prompted)
	}
	for _, want := range []string{"revert to generation 3", "-10.0.0.9 evil", "Dry run: nothing was written."} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "Recorded as generation") || strings.Contains(stdout, "Results:") {
		t.Errorf("something was written:\n%s", stdout)
	}
	wantCmd := "lemano revert web-07 --to 3 '/etc/my file' --expect-plan " + samplePlanDigest
	if !strings.HasPrefix(stderr, "error: ") || !strings.Contains(stderr, "\nhint: ") || !strings.Contains(stderr, wantCmd) ||
		!strings.Contains(stderr, "reads the server again and applies this plan only if it is unchanged") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

func TestRevertWithJSONOutputFailsWithNineEvenAtATerminal(t *testing.T) {
	var got v1alpha1.RevertRequest
	var calls int
	var prompted bool
	fc := pendingClient(t, &got, &calls, &prompted)
	code, stdout, stderr := runInput(t, fc, "", true, "--store", "/tmp/s.db", "revert", "web-07", "--to", "3", "-o", "json")
	if code != 9 || !got.DryRun || prompted {
		t.Fatalf("exit %d, request %+v, prompted %v", code, got, prompted)
	}
	var plan struct {
		FormatVersion string              `json:"formatVersion"`
		Plan          v1alpha1.RevertPlan `json:"plan"`
		Written       bool                `json:"written"`
	}
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil || plan.FormatVersion != "1.0" || plan.Plan.To != 3 || plan.Written {
		t.Errorf("stdout is not the plan: %v\n%s", err, stdout)
	}
	d := parseErrorDoc(t, stderr)
	if d.Error.Reason != "ConfirmationRequired" || d.Error.ExitCode != 9 || d.Error.Target != "web-07" ||
		!strings.Contains(d.Error.Hint, "lemano --store /tmp/s.db revert web-07 --to 3 -o json --expect-plan "+samplePlanDigest) ||
		!strings.Contains(d.Error.Hint, "applies this plan only if it is unchanged") {
		t.Errorf("error = %+v", d.Error)
	}
	// -o yaml: the plan in YAML, the failure in text.
	code, stdout, stderr = runInput(t, pendingClient(t, &got, &calls, &prompted), "", true, "revert", "web-07", "--to", "3", "-o", "yaml")
	if code != 9 || !strings.HasPrefix(stdout, "formatVersion:") || !strings.HasPrefix(stderr, "error: ") {
		t.Errorf("yaml: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestRevertConfirmationIsNotNeededWhenAnsweredOrNothingToDo(t *testing.T) {
	var got v1alpha1.RevertRequest
	var calls int
	var prompted bool
	// --auto-approve, --expect-plan and --dry-run never ask for
	// confirmation.
	for _, args := range [][]string{
		{"revert", "web-07", "--to", "3", "--expect-plan", samplePlanDigest, "--no-trial"},
		{"revert", "web-07", "--to", "3", "--expect-plan", samplePlanDigest, "-o", "json", "--no-trial"},
		{"revert", "web-07", "--to", "3", "--auto-approve", "--no-trial"},
		{"revert", "web-07", "--to", "3", "--dry-run"},
		{"revert", "web-07", "--to", "3", "--dry-run", "-o", "json"},
		{"revert", "web-07", "--to", "3", "--auto-approve", "-o", "json", "--no-trial"},
	} {
		code, _, stderr := runInput(t, pendingClient(t, &got, &calls, &prompted), "", false, args...)
		if code != ExitOK {
			t.Errorf("%v: exit %d, stderr %s", args, code, stderr)
		}
	}
	// A plan with nothing to revert has nothing to approve.
	empty := &fakeClient{t: t, revert: func(context.Context, v1alpha1.RevertRequest, client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
		return &v1alpha1.RevertResponse{Plan: &v1alpha1.RevertPlan{Target: "web-07", To: 3, Live: 4, Privilege: "root"}}, nil
	}}
	if code, stdout, _ := runInput(t, empty, "", false, "revert", "web-07", "--to", "3"); code != ExitOK || !strings.Contains(stdout, "Nothing to revert") {
		t.Errorf("nothing to revert: exit %d\n%s", code, stdout)
	}
	// A terminal is asked, not refused.
	if code, stdout, _ := runInput(t, revertingClient(t, &got), "yes\n", true, "revert", "web-07", "--to", "3"); code != ExitOK || !strings.Contains(stdout, "Enter a value") {
		t.Errorf("terminal: exit %d\n%s", code, stdout)
	}
}

func TestRevertConfirmationHintMentionsTheTrial(t *testing.T) {
	fc := &fakeClient{t: t, revert: func(context.Context, v1alpha1.RevertRequest, client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
		p := samplePlan()
		p.Trial = &v1alpha1.TrialPlan{Window: "10m"}
		return &v1alpha1.RevertResponse{Plan: p}, nil
	}}
	code, _, stderr := runInput(t, fc, "", false, "revert", "web-07", "--to", "3")
	if code != 9 || !strings.Contains(stderr, "lemano revert web-07 --to 3 --expect-plan "+samplePlanDigest) || !strings.Contains(stderr, "--auto-confirm") {
		t.Errorf("exit %d, stderr %s", code, stderr)
	}
}

func TestRevertApproveCommandOfAWrappingProgram(t *testing.T) {
	var got v1alpha1.RevertRequest
	var calls int
	var prompted bool
	code, _, stderr := runInput(t, pendingClient(t, &got, &calls, &prompted), "", false,
		"revert", "web-07", "--to", "3", "--approve-command", "lemano ansible revert -i inv web-07 --to 3")
	if code != 9 || !strings.Contains(stderr, "applies this plan only if it is unchanged: lemano ansible revert -i inv web-07 --to 3 --expect-plan "+samplePlanDigest) {
		t.Errorf("exit %d, stderr %s", code, stderr)
	}
}

// documentCommands are the commands that print a document with -o, with
// a command line that makes each succeed against a fake client.
func documentCommands() map[string][][]string {
	return map[string][][]string{
		"baseline":    {{"baseline", "web-07", "--show"}},
		"diff":        {{"diff", "web-07", "0", "1"}},
		"discover":    {{"discover", "web-07"}},
		"state list":  {{"state", "list", "web-07"}},
		"state show":  {{"state", "show", "web-07", "Package/nginx"}},
		"state pull":  {{"state", "pull", "web-07"}},
		"target list": {{"target", "list"}},
		"target show": {{"target", "show", "web-07"}},
		"history":     {{"history", "web-07"}},
		"revert":      {{"revert", "web-07", "--to", "0", "--dry-run"}},
		"summary":     {{"summary"}},
		"verify":      {{"verify", "web-07"}},
		"version":     {{"version"}},
		"secret list": {{"secret", "list"}},
	}
}

func documentClient(t *testing.T) *fakeClient {
	return &fakeClient{
		t: t,
		baseline: func(v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error) {
			return &v1alpha1.BaselineResponse{}, nil
		},
		diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) { return &v1alpha1.Diff{}, nil },
		discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
			return &v1alpha1.DiscoverResponse{}, nil
		},
		targets: func(v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) { return &v1alpha1.TargetList{}, nil },
		target:  func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) { return &v1alpha1.Target{}, nil },
		objects: func(v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) { return &v1alpha1.ObjectList{}, nil },
		state:   func(v1alpha1.StateRequest) (*v1alpha1.StateList, error) { return &v1alpha1.StateList{}, nil },
		declare: func(v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error) { return sampleDeclaration(), nil },
		object:  func(v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) { return &v1alpha1.ObjectDetail{}, nil },
		history: func(v1alpha1.HistoryRequest) (*v1alpha1.History, error) { return &v1alpha1.History{}, nil },
		revert: func(context.Context, v1alpha1.RevertRequest, client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
			return &v1alpha1.RevertResponse{Plan: &v1alpha1.RevertPlan{}}, nil
		},
		summary: func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) {
			return &v1alpha1.Summary{FormatVersion: v1alpha1.SummaryFormatVersion}, nil
		},
		verify: func(v1alpha1.VerifyRequest) (*v1alpha1.VerifyResult, error) {
			return &v1alpha1.VerifyResult{OK: true}, nil
		},
		listSecrets: func() (*v1alpha1.SecretList, error) { return &v1alpha1.SecretList{}, nil },
	}
}

// TestEveryDocumentCarriesFormatVersion runs every command that has -o
// with -o json and -o yaml: the document opens with formatVersion. A new
// command with -o must be added to documentCommands. The one exception is
// the declaration state pull writes: a Spec, whose apiVersion is its
// version.
func TestEveryDocumentCarriesFormatVersion(t *testing.T) {
	covered := documentCommands()
	// The commands of the tree that have an output flag are all covered.
	var walk func(c *cobra.Command, path string)
	walk = func(c *cobra.Command, path string) {
		for _, sub := range c.Commands() {
			p := strings.TrimPrefix(path+" "+sub.Name(), " ")
			if sub.Flags().Lookup("output") != nil {
				if _, ok := covered[p]; !ok {
					t.Errorf("lemano %s has -o and no case in documentCommands", p)
				}
			}
			walk(sub, p)
		}
	}
	walk((&app{}).rootCommand(), "")
	for name, lines := range covered {
		for _, args := range lines {
			if name == "state pull" {
				for _, format := range []string{"json", "yaml"} {
					_, out, _ := run(t, documentClient(t), append(append([]string{}, args...), "-o", format)...)
					if strings.Contains(out, "formatVersion") || !strings.Contains(out, "apiVersion") {
						t.Errorf("%v -o %s: a declaration has an apiVersion and no formatVersion:\n%.200s", args, format, out)
					}
				}
				continue
			}
			code, out, stderr := run(t, documentClient(t), append(append([]string{}, args...), "-o", "json")...)
			if code != ExitOK {
				t.Errorf("%s: exit %d, stderr %s", name, code, stderr)
				continue
			}
			if !strings.HasPrefix(out, "{\n  \"formatVersion\": \"") {
				t.Errorf("%v: no formatVersion first:\n%.200s", args, out)
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(out), &doc); err != nil || doc["formatVersion"] == "" {
				t.Errorf("%v: %v, formatVersion %v", args, err, doc["formatVersion"])
			}
			_, out, _ = run(t, documentClient(t), append(append([]string{}, args...), "-o", "yaml")...)
			if !strings.HasPrefix(out, "formatVersion: ") {
				t.Errorf("%v: yaml has no formatVersion first:\n%.200s", args, out)
			}
		}
	}
}

// The facts behind a reason travel in the error object as data, and a
// reason without any leaves the field out.
func TestJSONErrorCarriesDetails(t *testing.T) {
	gen, ends := int64(3), time.Date(2026, 11, 24, 10, 5, 0, 0, time.UTC)
	tests := []struct {
		name string
		err  *v1alpha1.Error
		code int
		want string
	}{
		{"pending", &v1alpha1.Error{Reason: v1alpha1.ReasonTrialPending, Message: "m", Target: "web1",
			Details: &v1alpha1.ErrorDetails{Generation: &gen, EndsAt: &ends}}, ExitUsage,
			`"details":{"generation":3,"endsAt":"2026-11-24T10:05:00Z"}`},
		{"unfinished", &v1alpha1.Error{Reason: v1alpha1.ReasonUnfinishedTrial, Message: "m", Target: "web1",
			Details: &v1alpha1.ErrorDetails{Trials: []string{"a1", "b2"}}}, ExitUsage, `"details":{"trials":["a1","b2"]}`},
		{"none", &v1alpha1.Error{Reason: v1alpha1.ReasonNoUnfinishedTrial, Message: "m", Target: "web1"}, ExitUsage, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) { return nil, tt.err }}
			code, _, stderr := run(t, fc, "target", "show", "web1", "-o", "json")
			if code != tt.code {
				t.Fatalf("exit %d, want %d", code, tt.code)
			}
			d := parseErrorDoc(t, stderr)
			if d.Error.Reason != string(tt.err.Reason) {
				t.Errorf("reason = %q", d.Error.Reason)
			}
			if tt.want == "" {
				if strings.Contains(stderr, "details") {
					t.Errorf("a reason without details prints them: %s", stderr)
				}
			} else if !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr lacks %s:\n%s", tt.want, stderr)
			}
		})
	}
}

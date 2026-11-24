// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
)

// fakeClient answers with canned responses; nil functions fail the test.
type fakeClient struct {
	t        *testing.T
	discover func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error)
	targets  func(v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error)
	target   func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error)
	diff     func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error)
	objects  func(v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error)
	object   func(v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error)
	state    func(v1alpha1.StateRequest) (*v1alpha1.StateList, error)
	declare  func(v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error)
	verify   func(v1alpha1.VerifyRequest) (*v1alpha1.VerifyResult, error)
	unlock   func(v1alpha1.UnlockRequest) (*v1alpha1.UnlockResponse, error)
	baseline func(v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error)
	summary  func(v1alpha1.SummaryRequest) (*v1alpha1.Summary, error)
	history  func(v1alpha1.HistoryRequest) (*v1alpha1.History, error)

	setSecret    func(v1alpha1.SetSecretRequest) (*v1alpha1.SetSecretResponse, error)
	listSecrets  func() (*v1alpha1.SecretList, error)
	deleteSecret func(v1alpha1.DeleteSecretRequest) (*v1alpha1.DeleteSecretResponse, error)

	closed bool

	revert   func(context.Context, v1alpha1.RevertRequest, client.RevertPrompter) (*v1alpha1.RevertResponse, error)
	endTrial func(v1alpha1.EndTrialRequest) (*v1alpha1.EndTrialResponse, error)
}

func (f *fakeClient) EndTrial(_ context.Context, r v1alpha1.EndTrialRequest) (*v1alpha1.EndTrialResponse, error) {
	if f.endTrial == nil {
		return nil, f.unexpected("EndTrial")
	}
	return f.endTrial(r)
}

func (f *fakeClient) Revert(ctx context.Context, r v1alpha1.RevertRequest, p client.RevertPrompter) (*v1alpha1.RevertResponse, error) {
	if f.revert == nil {
		return nil, f.unexpected("Revert")
	}
	return f.revert(ctx, r, p)
}

func (f *fakeClient) unexpected(name string) error {
	f.t.Helper()
	f.t.Errorf("unexpected call to %s", name)
	return &v1alpha1.Error{Reason: v1alpha1.ReasonInternal, Message: "unexpected " + name}
}

func (f *fakeClient) Init(context.Context, v1alpha1.InitRequest) (*v1alpha1.InitResponse, error) {
	return nil, f.unexpected("Init")
}

func (f *fakeClient) Version(context.Context) (*v1alpha1.VersionInfo, error) {
	return &v1alpha1.VersionInfo{Engine: "v9", Wire: 1, Script: "0.1.0", StoreSchema: 1, GenerationFormat: 1, Go: "go1.27.3"}, nil
}

func (f *fakeClient) Discover(_ context.Context, r v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
	if f.discover == nil {
		return nil, f.unexpected("Discover")
	}
	return f.discover(r)
}

func (f *fakeClient) GetTargets(_ context.Context, r v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
	if f.targets == nil {
		return nil, f.unexpected("GetTargets")
	}
	return f.targets(r)
}

func (f *fakeClient) GetTarget(_ context.Context, r v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
	if f.target == nil {
		return nil, f.unexpected("GetTarget")
	}
	return f.target(r)
}

func (f *fakeClient) History(_ context.Context, r v1alpha1.HistoryRequest) (*v1alpha1.History, error) {
	if f.history != nil {
		return f.history(r)
	}
	return nil, f.unexpected("History")
}

func (f *fakeClient) Diff(_ context.Context, r v1alpha1.DiffRequest) (*v1alpha1.Diff, error) {
	if f.diff == nil {
		return nil, f.unexpected("Diff")
	}
	return f.diff(r)
}

func (f *fakeClient) GetObjects(_ context.Context, r v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
	if f.objects == nil {
		return nil, f.unexpected("GetObjects")
	}
	return f.objects(r)
}

func (f *fakeClient) GetObject(_ context.Context, r v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) {
	if f.object == nil {
		return nil, f.unexpected("GetObject")
	}
	return f.object(r)
}

func (f *fakeClient) GetState(_ context.Context, r v1alpha1.StateRequest) (*v1alpha1.StateList, error) {
	if f.state == nil {
		return nil, f.unexpected("GetState")
	}
	return f.state(r)
}

func (f *fakeClient) GetDeclaration(_ context.Context, r v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error) {
	if f.declare == nil {
		return nil, f.unexpected("GetDeclaration")
	}
	return f.declare(r)
}

func (f *fakeClient) GetContents(context.Context, v1alpha1.ContentsRequest) (*v1alpha1.Contents, error) {
	return nil, f.unexpected("GetContents")
}

func (f *fakeClient) Baseline(_ context.Context, r v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error) {
	if f.baseline == nil {
		return nil, f.unexpected("Baseline")
	}
	return f.baseline(r)
}

func (f *fakeClient) Summary(_ context.Context, r v1alpha1.SummaryRequest) (*v1alpha1.Summary, error) {
	if f.summary == nil {
		return nil, f.unexpected("Summary")
	}
	return f.summary(r)
}

func (f *fakeClient) Verify(_ context.Context, r v1alpha1.VerifyRequest) (*v1alpha1.VerifyResult, error) {
	if f.verify == nil {
		return nil, f.unexpected("Verify")
	}
	return f.verify(r)
}

func (f *fakeClient) Unlock(_ context.Context, r v1alpha1.UnlockRequest) (*v1alpha1.UnlockResponse, error) {
	if f.unlock == nil {
		return nil, f.unexpected("Unlock")
	}
	return f.unlock(r)
}

func (f *fakeClient) RekeyTarget(context.Context, v1alpha1.RekeyRequest) (*v1alpha1.RekeyResponse, error) {
	return nil, f.unexpected("RekeyTarget")
}

func (f *fakeClient) ConfirmIdentity(context.Context, v1alpha1.ConfirmIdentityRequest) (*v1alpha1.ConfirmIdentityResponse, error) {
	return nil, f.unexpected("ConfirmIdentity")
}

func (f *fakeClient) SetSecret(_ context.Context, r v1alpha1.SetSecretRequest) (*v1alpha1.SetSecretResponse, error) {
	if f.setSecret == nil {
		return nil, f.unexpected("SetSecret")
	}
	return f.setSecret(r)
}

func (f *fakeClient) ListSecrets(context.Context) (*v1alpha1.SecretList, error) {
	if f.listSecrets == nil {
		return nil, f.unexpected("ListSecrets")
	}
	return f.listSecrets()
}

func (f *fakeClient) DeleteSecret(_ context.Context, r v1alpha1.DeleteSecretRequest) (*v1alpha1.DeleteSecretResponse, error) {
	if f.deleteSecret == nil {
		return nil, f.unexpected("DeleteSecret")
	}
	return f.deleteSecret(r)
}

func (f *fakeClient) Close() error {
	f.closed = true
	return nil
}

// run runs the CLI with fc and returns the exit code, stdout and stderr.
func run(t *testing.T, fc *fakeClient, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(t.Context(), args, Options{
		Version: "v9",
		Stdout:  &stdout,
		Stderr:  &stderr,
		Getenv:  func(string) string { return "" },
		NewClient: func(client.Options) (client.Interface, error) {
			return fc, nil
		},
	})
	return code, stdout.String(), stderr.String()
}

func TestUsageErrors(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{"unknown command", []string{"frobnicate"}},
		{"unknown flag", []string{"target", "list", "--nope"}},
		{"missing argument", []string{"history"}},
		{"bad output", []string{"version", "-o", "xml"}},
		{"bad sequence", []string{"diff", "web-07", "0", "one"}},
		{"unlock without force", []string{"unlock", "web-07"}},
		{"names and selector", []string{"discover", "web-07", "-l", "role=web"}},
		{"bad subcommand", []string{"target", "pods"}},
		{"bad log level", []string{"--log-level", "loud", "version"}},
		{"rekey without fingerprint", []string{"target", "rekey", "web-07"}},
		{"parallel zero", []string{"discover", "--parallel", "0"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := run(t, &fakeClient{t: t}, tt.args...)
			if code != ExitUsage {
				t.Errorf("exit code = %d, want %d; stderr: %s", code, ExitUsage, stderr)
			}
			if !strings.HasPrefix(stderr, "error: ") {
				t.Errorf("stderr = %q, want an error line", stderr)
			}
		})
	}
}

func TestExitCodes(t *testing.T) {
	for reason, want := range map[v1alpha1.Reason]int{
		v1alpha1.ReasonInvalid:             ExitUsage,
		v1alpha1.ReasonNotFound:            ExitError,
		v1alpha1.ReasonUnreachable:         ExitConnection,
		v1alpha1.ReasonHostKeyUnknown:      ExitIdentity,
		v1alpha1.ReasonHostKeyChanged:      ExitIdentity,
		v1alpha1.ReasonFingerprintMismatch: ExitIdentity,
		v1alpha1.ReasonIdentityChanged:     ExitIdentity,
		v1alpha1.ReasonLockHeld:            ExitLock,
		v1alpha1.ReasonIntegrity:           ExitIntegrity,
		v1alpha1.ReasonCanceled:            ExitInterrupted,
		v1alpha1.ReasonInternal:            ExitError,
	} {
		t.Run(string(reason), func(t *testing.T) {
			fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) {
				return nil, &v1alpha1.Error{Reason: reason, Message: "boom"}
			}}
			code, _, stderr := run(t, fc, "target", "show", "web-07")
			if code != want {
				t.Errorf("exit code = %d, want %d", code, want)
			}
			if !strings.Contains(stderr, "error: boom") {
				t.Errorf("stderr = %q", stderr)
			}
			if !fc.closed {
				t.Error("client not closed")
			}
		})
	}
}

func TestDiscoverReportsEachFailureAndHighestCode(t *testing.T) {
	gen := int64(0)
	fc := &fakeClient{t: t, discover: func(r v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		if r.Parallel != 5 || r.Filename != "lab" || !r.AcceptNewHostKey {
			t.Errorf("request = %+v", r)
		}
		return &v1alpha1.DiscoverResponse{Run: "run-1", Results: []v1alpha1.DiscoverResult{
			{Target: "ok", Result: v1alpha1.PassChanged, Generation: &gen, Privilege: "root",
				HostKey: &v1alpha1.HostKey{Type: "ssh-ed25519", Fingerprint: "SHA256:abc", NewlyPinned: true}},
			{Target: "down", Result: v1alpha1.PassUnreachable, Error: &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "connect to 10.0.0.2:22: refused"}},
			{Target: "busy", Error: &v1alpha1.Error{Reason: v1alpha1.ReasonLockHeld, Target: "busy", Message: "busy is locked by a@b"}},
		}}, nil
	}}
	code, stdout, stderr := run(t, fc, "discover", "-f", "lab", "--accept-new-host-key")
	if code != ExitLock {
		t.Errorf("exit code = %d, want %d", code, ExitLock)
	}
	for _, want := range []string{"ok ", "first discovery", "pinned SHA256:abc", "down ", "unreachable", "busy ", "not run"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	for _, want := range []string{"error: down: connect to", "error: busy: busy is locked", "lemano unlock busy --force"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

func TestDiscoverPartialExitsSeven(t *testing.T) {
	partial := v1alpha1.DiscoverResult{Target: "half", Result: v1alpha1.PassPartial, Privilege: "root",
		Errors: []v1alpha1.PassError{{Kind: "connector", Scope: "run", Message: "command timeout after 1m0s"}}}
	tests := []struct {
		name    string
		results []v1alpha1.DiscoverResult
		want    int
	}{
		{"partial only", []v1alpha1.DiscoverResult{partial, {Target: "ok", Result: v1alpha1.PassUnchanged}}, ExitPartial},
		{"partial and lock held", []v1alpha1.DiscoverResult{partial,
			{Target: "busy", Error: &v1alpha1.Error{Reason: v1alpha1.ReasonLockHeld, Target: "busy", Message: "busy is locked"}}}, ExitPartial},
		{"complete", []v1alpha1.DiscoverResult{{Target: "ok", Result: v1alpha1.PassUnchanged}}, ExitOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := &fakeClient{t: t, discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
				return &v1alpha1.DiscoverResponse{Run: "run-1", Results: tt.results}, nil
			}}
			code, _, stderr := run(t, fc, "discover")
			if code != tt.want {
				t.Errorf("exit code = %d, want %d; stderr: %s", code, tt.want, stderr)
			}
			if tt.want == ExitPartial && !strings.Contains(stderr, "partial: half: connector run: command timeout") {
				t.Errorf("stderr does not report the partial pass:\n%s", stderr)
			}
		})
	}
}

func TestDiscoverDetailedExitcode(t *testing.T) {
	gen := int64(3)
	written := v1alpha1.DiscoverResult{Target: "new", Result: v1alpha1.PassChanged, Generation: &gen}
	writtenPartial := v1alpha1.DiscoverResult{Target: "half", Result: v1alpha1.PassPartial, Generation: &gen,
		Errors: []v1alpha1.PassError{{Kind: "Sysctl", Scope: "sysctl", Message: "sysctl: command not found"}}}
	unchanged := v1alpha1.DiscoverResult{Target: "same", Result: v1alpha1.PassUnchanged}
	down := v1alpha1.DiscoverResult{Target: "down", Result: v1alpha1.PassUnreachable,
		Error: &v1alpha1.Error{Reason: v1alpha1.ReasonUnreachable, Message: "refused"}}
	busy := v1alpha1.DiscoverResult{Target: "busy",
		Error: &v1alpha1.Error{Reason: v1alpha1.ReasonLockHeld, Target: "busy", Message: "busy is locked"}}
	moved := v1alpha1.DiscoverResult{Target: "moved", Result: v1alpha1.PassChanged,
		Error: &v1alpha1.Error{Reason: v1alpha1.ReasonIdentityChanged, Message: "identity changed"}}
	tests := []struct {
		name       string
		results    []v1alpha1.DiscoverResult
		flag, want int
	}{
		{"a generation was written", []v1alpha1.DiscoverResult{written, unchanged}, 1, ExitChanged},
		{"nothing written", []v1alpha1.DiscoverResult{unchanged}, 1, ExitOK},
		{"without the flag a write exits 0", []v1alpha1.DiscoverResult{written}, 0, ExitOK},
		{"partial pass beats a write", []v1alpha1.DiscoverResult{written, writtenPartial}, 1, ExitPartial},
		{"partial pass that wrote", []v1alpha1.DiscoverResult{writtenPartial}, 1, ExitPartial},
		{"unreachable beats a write", []v1alpha1.DiscoverResult{written, down}, 1, ExitConnection},
		{"lock held beats a write", []v1alpha1.DiscoverResult{written, busy}, 1, ExitLock},
		{"identity change beats a write", []v1alpha1.DiscoverResult{written, moved}, 1, ExitIdentity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := &fakeClient{t: t, discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
				return &v1alpha1.DiscoverResponse{Run: "run-1", Results: tt.results}, nil
			}}
			args := []string{"discover"}
			if tt.flag == 1 {
				args = append(args, "--detailed-exitcode")
			}
			code, _, stderr := run(t, fc, args...)
			if code != tt.want {
				t.Errorf("exit code = %d, want %d; stderr: %s", code, tt.want, stderr)
			}
			if tt.want == ExitChanged && stderr != "" {
				t.Errorf("a change is not an error, yet stderr says:\n%s", stderr)
			}
		})
	}

	t.Run("interrupted beats a write", func(t *testing.T) {
		fc := &fakeClient{t: t, discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
			return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonCanceled, Message: "interrupted"}
		}}
		if code, _, _ := run(t, fc, "discover", "--detailed-exitcode"); code != ExitInterrupted {
			t.Errorf("exit code = %d, want %d", code, ExitInterrupted)
		}
	})
}

func TestDiscoverExpectedGapsAreNotFailures(t *testing.T) {
	gap := v1alpha1.PassError{Kind: "fact", Scope: "ssh.permitRootLogin", Message: "permission denied", Expected: true}
	fc := &fakeClient{t: t, discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		return &v1alpha1.DiscoverResponse{Run: "run-1", Results: []v1alpha1.DiscoverResult{
			{Target: "nosudo", Result: v1alpha1.PassUnchanged, Privilege: "user", Errors: []v1alpha1.PassError{gap}},
		}}, nil
	}}
	code, stdout, stderr := run(t, fc, "discover")
	if code != ExitOK || stderr != "" {
		t.Errorf("exit code = %d, stderr = %q; want 0 and nothing on stderr", code, stderr)
	}
	for _, want := range []string{"1 skipped (needs root)", "skipped (needs root): nosudo: fact ssh.permitRootLogin: permission denied"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}

	// A partial pass reports only its other errors on standard error.
	fc.discover = func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		return &v1alpha1.DiscoverResponse{Run: "run-1", Results: []v1alpha1.DiscoverResult{
			{Target: "nosudo", Result: v1alpha1.PassPartial, Privilege: "user", Errors: []v1alpha1.PassError{
				gap, {Kind: "Sysctl", Scope: "sysctl", Message: "sysctl: command not found"},
			}},
		}}, nil
	}
	code, stdout, stderr = run(t, fc, "discover")
	if code != ExitPartial || !strings.Contains(stderr, "partial: nosudo: Sysctl sysctl: sysctl: command not found") || strings.Contains(stderr, "permitRootLogin") {
		t.Errorf("exit code = %d, stderr:\n%s\nwant 7 and only the unexpected error", code, stderr)
	}
	if !strings.Contains(stdout, "1 read error(s)") || !strings.Contains(stdout, "skipped (needs root): nosudo: fact ssh.permitRootLogin") {
		t.Errorf("stdout:\n%s", stdout)
	}
}

func TestGetTargetNamesEveryGap(t *testing.T) {
	tg := &v1alpha1.Target{
		Metadata: v1alpha1.ObjectMeta{Name: "nosudo"},
		Spec:     v1alpha1.TargetSpec{Connector: v1alpha1.ConnectorSpec{Host: "10.0.0.5", Privilege: v1alpha1.PrivilegeUser}},
		Status: &v1alpha1.TargetStatus{
			LastPass: &v1alpha1.PassSummary{ID: "pass-1", Result: v1alpha1.PassChanged, Privilege: "user", Errors: []v1alpha1.PassError{
				{Kind: "fact", Scope: "ssh.permitRootLogin", Message: "permission denied", Expected: true},
			}},
			Coverage: &v1alpha1.Coverage{KindsRead: []string{"Sysctl"}, KindsFailed: []string{}, KindsSkipped: []string{"FirewallRule"}},
		},
	}
	fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) { return tg, nil }}
	code, stdout, _ := run(t, fc, "target", "show", "nosudo")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	for _, want := range []string{
		"1 skipped (needs root); kinds skipped: FirewallRule",
		"skipped (needs root): fact ssh.permitRootLogin: permission denied",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
}

func TestHelpListsExitCodes(t *testing.T) {
	code, out, _ := run(t, &fakeClient{t: t}, "--help")
	if code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"7    partial", "8    changed", "130  interrupted", "treat any code not listed here as a failure"} {
		if !strings.Contains(out, want) {
			t.Errorf("help lacks %q", want)
		}
	}
}

func TestVerifyBreakExitsWithIntegrity(t *testing.T) {
	fc := &fakeClient{t: t, verify: func(v1alpha1.VerifyRequest) (*v1alpha1.VerifyResult, error) {
		return &v1alpha1.VerifyResult{Target: "web-07", Generations: 1,
			Break: &v1alpha1.ChainBreak{Seq: 1, Kind: "hash-mismatch", Detail: "the document hashes to sha256:aa but records sha256:bb"}}, nil
	}}
	code, stdout, _ := run(t, fc, "verify", "web-07")
	if code != ExitIntegrity {
		t.Errorf("exit code = %d, want %d", code, ExitIntegrity)
	}
	if !strings.Contains(stdout, "broken at generation 1 (hash-mismatch)") {
		t.Errorf("stdout = %q", stdout)
	}
	fc.verify = func(v1alpha1.VerifyRequest) (*v1alpha1.VerifyResult, error) {
		return &v1alpha1.VerifyResult{Target: "web-07", OK: true, Generations: 2}, nil
	}
	if code, stdout, _ := run(t, fc, "verify", "web-07"); code != ExitOK || !strings.Contains(stdout, "no errors were found") {
		t.Errorf("verified: code %d, stdout %q", code, stdout)
	}
}

func TestOutputFormats(t *testing.T) {
	seen := time.Date(2026, 11, 4, 9, 12, 20, 0, time.UTC)
	tgt := &v1alpha1.Target{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindTarget},
		Metadata: v1alpha1.ObjectMeta{Name: "web-07", Labels: map[string]string{"country": "NO", "power": "off", "release": "1.10", "role": "web"}},
		Spec: v1alpha1.TargetSpec{Connector: v1alpha1.ConnectorSpec{Type: "ssh", Host: "10.0.4.17", Port: 22, User: "lemano", Credential: "agent",
			Timeouts: v1alpha1.Timeouts{Connect: "10s", Command: "1m0s", Pass: "10m0s"}}},
		Status: &v1alpha1.TargetStatus{LastPass: &v1alpha1.PassSummary{ID: "pass-1", StartedAt: seen, Result: v1alpha1.PassUnchanged}, Conditions: []v1alpha1.Condition{}},
	}
	fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) { return tgt, nil }}

	code, out, _ := run(t, fc, "target", "show", "web-07", "-o", "json")
	if code != ExitOK {
		t.Fatalf("json: exit %d", code)
	}
	var back v1alpha1.Target
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("json output does not parse: %v", err)
	}
	if diff := cmp.Diff(*tgt, back); diff != "" {
		t.Errorf("json round trip (-want +got):\n%s", diff)
	}

	code, out, _ = run(t, fc, "target", "show", "web-07", "-o", "yaml")
	if code != ExitOK {
		t.Fatalf("yaml: exit %d", code)
	}
	for _, want := range []string{
		"apiVersion: lemano.dev/v1alpha1\n", "kind: Target\n", "  name: web-07\n",
		`    country: "NO"` + "\n", `    power: "off"` + "\n", `    release: "1.10"` + "\n", "    role: web\n",
		"    port: 22\n", "  conditions: []\n", `    startedAt: "2026-11-04T09:12:20Z"` + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("yaml lacks %q:\n%s", want, out)
		}
	}

	code, out, _ = run(t, fc, "target", "show", "web-07")
	if code != ExitOK || !strings.HasPrefix(out, "NAME") || !strings.Contains(out, "unchanged") {
		t.Errorf("table: exit %d:\n%s", code, out)
	}
}

func TestUnlockForce(t *testing.T) {
	fc := &fakeClient{t: t, unlock: func(r v1alpha1.UnlockRequest) (*v1alpha1.UnlockResponse, error) {
		return &v1alpha1.UnlockResponse{Target: r.Name, Holder: v1alpha1.LockHolder{User: "alice", Hostname: "laptop", PID: 7, Command: "discover"}}, nil
	}}
	code, out, _ := run(t, fc, "unlock", "web-07", "--force")
	if code != ExitOK || !strings.Contains(out, "held by alice@laptop (pid 7, discover") {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

func TestVersion(t *testing.T) {
	code, out, _ := run(t, &fakeClient{t: t}, "version")
	if code != ExitOK || !strings.HasPrefix(out, "lemano v9\n") {
		t.Errorf("exit %d, stdout %q", code, out)
	}
}

func TestAge(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		45 * time.Second: "45s", 5 * time.Minute: "5m", 3 * time.Hour: "3h", 72 * time.Hour: "3d",
	} {
		if got := age(now.Add(-d), now); got != want {
			t.Errorf("age(%s) = %q, want %q", d, got, want)
		}
	}
	if age(time.Time{}, now) != "-" {
		t.Error("zero time")
	}
}

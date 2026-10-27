// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

// fakeResolver answers with fixed settings and records what it was asked.
type fakeResolver struct {
	mu   sync.Mutex
	got  []connector.Target
	fill func(connector.Target) connector.Target
	res  connector.Resolution
	err  error
}

func (r *fakeResolver) Resolve(_ context.Context, t connector.Target) (connector.Target, connector.Resolution, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, t)
	if r.err != nil {
		return t, connector.Resolution{}, r.err
	}
	if r.fill != nil {
		t = r.fill(t)
	}
	return t, r.res, nil
}

// recordingConnector passes Open on and keeps the targets it was given.
type recordingConnector struct {
	connector.Connector
	mu     sync.Mutex
	opened []connector.Target
}

func (c *recordingConnector) Open(ctx context.Context, t connector.Target) (connector.Session, error) {
	c.mu.Lock()
	c.opened = append(c.opened, t)
	c.mu.Unlock()
	return c.Connector.Open(ctx, t)
}

// defaultedTarget is a target whose file states no port, user or
// credential.
func defaultedTarget(name string) targets.Target {
	t := target(name, nil)
	t.Connector.SSHConfig = true
	t.Connector.Defaulted = []string{targets.SettingPort, targets.SettingUser, targets.SettingCredential}
	return t
}

func TestDiscoverResolvesConnection(t *testing.T) {
	h := newHarness(t)
	h.host("web", ok(testutil.DebianFacts("web")))
	rec := &recordingConnector{Connector: testutil.WithPassIDs(h.fake)}
	h.eng.connect = func(bool) (connector.Connector, error) { return rec, nil }
	r := &fakeResolver{
		fill: func(t connector.Target) connector.Target {
			t.Host, t.OriginalHost, t.Port, t.User = "10.9.9.9", t.Host, 2222, "ops"
			t.Jumps = []connector.Hop{{Name: "bastion", Host: "10.0.0.5", User: "jump"}}
			t.IdentityFiles = []string{"/home/me/.ssh/id_work"}
			return t
		},
		res: connector.Resolution{SSHConfig: connector.SSHConfigRead, Sources: map[string]connector.Source{
			connector.SettingHost: connector.SourceSSHConfig, connector.SettingPort: connector.SourceSSHConfig,
			connector.SettingUser: connector.SourceSSHConfig, connector.SettingProxyJump: connector.SourceSSHConfig,
		}},
	}
	h.eng.resolver = r

	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: []targets.Target{defaultedTarget("web")}})
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	res := resp.Results[0]
	if res.Error != nil {
		t.Fatalf("result error: %v", res.Error)
	}
	if len(r.got) != 1 {
		t.Fatalf("resolver asked %d times, want once", len(r.got))
	}
	if g := r.got[0]; g.Port != 0 || g.User != "" || g.Credential != "" || !g.SSHConfig {
		t.Errorf("the resolver got %+v; want the settings the file leaves out empty and sshConfig on", g)
	}
	if len(rec.opened) != 1 || rec.opened[0].Host != "10.9.9.9" || len(rec.opened[0].Jumps) != 1 {
		t.Errorf("the connector opened %+v; want the resolved target", rec.opened)
	}
	want := &v1alpha1.Connection{
		SSHConfig: "read", Host: "10.9.9.9", Port: 2222, User: "ops",
		IdentityFiles: []string{"/home/me/.ssh/id_work"}, Jumps: []string{"jump@10.0.0.5:22"},
		ConnectTimeout: "10s",
		Sources:        map[string]string{"host": "sshConfig", "port": "sshConfig", "user": "sshConfig", "proxyJump": "sshConfig"},
	}
	if diff := cmp.Diff(want, res.Connection); diff != "" {
		t.Errorf("result connection (-want +got):\n%s", diff)
	}
	got, err := h.eng.GetTarget(t.Context(), "web")
	if err != nil {
		t.Fatalf("GetTarget: %v", err)
	}
	if diff := cmp.Diff(want, got.Status.Connection); diff != "" {
		t.Errorf("stored connection (-want +got):\n%s", diff)
	}
	// The stored copy still says what the file left out, so that rekey
	// resolves it the same way.
	stored, err := h.eng.StoredTarget(t.Context(), "web")
	if err != nil {
		t.Fatal(err)
	}
	ct, err := connectorTarget(stored)
	if err != nil {
		t.Fatal(err)
	}
	if ct.Port != 0 || ct.User != "" || ct.Credential != "" || !ct.SSHConfig {
		t.Errorf("connector target from the stored copy = %+v; want the defaulted settings empty", ct)
	}
}

func TestDiscoverResolveFailure(t *testing.T) {
	h := newHarness(t)
	h.host("web", ok(testutil.DebianFacts("web")))
	rec := &recordingConnector{Connector: testutil.WithPassIDs(h.fake)}
	h.eng.connect = func(bool) (connector.Connector, error) { return rec, nil }
	h.eng.resolver = &fakeResolver{err: &connector.SSHConfigError{Host: "web", ExitStatus: 255, Stderr: "line 2: Bad configuration option: bogus"}}

	got := h.discover(t, []targets.Target{defaultedTarget("web")})
	if got[0].Reason != string(v1alpha1.ReasonUnreachable) || got[0].Result != "unreachable" {
		t.Errorf("result = %+v, want an unreachable pass", got[0])
	}
	if !strings.Contains(got[0].Message, "exit status 255") || !strings.Contains(got[0].Message, "bogus") {
		t.Errorf("message %q should carry ssh's exit status and diagnostic", got[0].Message)
	}
	if len(rec.opened) != 0 {
		t.Errorf("a target whose settings could not be resolved was connected: %+v", rec.opened)
	}
}

func TestJumpHostKeyChanged(t *testing.T) {
	h := newHarness(t)
	presented := connector.HostKey{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("new")}
	h.fake.Add("web", fakeHostWithErr(&connector.JumpHostError{Address: "10.0.0.5:22", Index: 1, Count: 1,
		Err: &connector.ChangedHostKeyError{Address: "10.0.0.5:22", Presented: presented,
			Pinned: []connector.HostKey{{Type: "ssh-ed25519", Fingerprint: testutil.Fingerprint("old")}}}}))
	resp, err := h.eng.Discover(t.Context(), DiscoverInput{Targets: []targets.Target{target("web", nil)}})
	if err != nil {
		t.Fatal(err)
	}
	e := resp.Results[0].Error
	if e == nil || e.Reason != v1alpha1.ReasonHostKeyChanged || e.JumpHost != "10.0.0.5:22" {
		t.Fatalf("error = %+v, want HostKeyChanged at jump host 10.0.0.5:22", e)
	}
	if !strings.Contains(e.Message, "jump host 10.0.0.5:22") {
		t.Errorf("message %q should name the jump host", e.Message)
	}
	tg, err := h.eng.GetTarget(t.Context(), "web")
	if err != nil {
		t.Fatal(err)
	}
	var msg string
	for _, c := range tg.Status.Conditions {
		if c.Type == v1alpha1.ConditionHostKeyChanged {
			msg = c.Message
		}
	}
	if !strings.Contains(msg, "lemano target rekey web --jump 10.0.0.5:22 --fingerprint "+presented.Fingerprint) {
		t.Errorf("condition message %q should say how to re-pin the jump host", msg)
	}
}

// rekeyRecorder is a Rekeyer that records the target it is given.
type rekeyRecorder struct{ got []connector.Target }

func (r *rekeyRecorder) Rekey(_ context.Context, t connector.Target, fp string) (connector.HostKey, error) {
	r.got = append(r.got, t)
	return connector.HostKey{Type: "ssh-ed25519", Fingerprint: fp, NewlyPinned: true}, nil
}

func TestRekeyJumpHost(t *testing.T) {
	h := newHarness(t)
	rk := &rekeyRecorder{}
	h.eng.rekeyer = rk
	h.eng.resolver = &fakeResolver{fill: func(t connector.Target) connector.Target {
		t.Jumps = []connector.Hop{
			{Name: "gw", Host: "gw.example.com", ProxyCommand: "run-gw %h"},
			{Name: "ops@bastion:2200", Host: "10.0.0.5", Port: 2200, User: "ops", IdentityFiles: []string{"/k"}},
		}
		return t
	}, res: connector.Resolution{SSHConfig: connector.SSHConfigRead}}
	fp := testutil.Fingerprint("bastion")
	tgt := TargetFromFile(target("web", nil))

	resp, err := h.eng.RekeyTarget(t.Context(), tgt, fp, "10.0.0.5:2200")
	if err != nil {
		t.Fatalf("RekeyTarget: %v", err)
	}
	if resp.Jump != "10.0.0.5:2200" || resp.HostKey.Fingerprint != fp {
		t.Errorf("response = %+v", resp)
	}
	got := rk.got[0]
	if got.Address() != "10.0.0.5:2200" || got.User != "ops" || len(got.Jumps) != 1 || got.Jumps[0].Host != "gw.example.com" || got.ProxyCommand != "" {
		t.Errorf("rekeyed %+v; want the bastion reached through gw", got)
	}

	// The first hop, by the name the jump list gives it, keeps its proxy
	// command and has no jump host before it.
	if _, err := h.eng.RekeyTarget(t.Context(), tgt, fp, "gw"); err != nil {
		t.Fatalf("RekeyTarget gw: %v", err)
	}
	if got := rk.got[1]; got.Host != "gw.example.com" || len(got.Jumps) != 0 || got.ProxyCommand != "run-gw %h" {
		t.Errorf("rekeyed %+v; want gw with its proxy command", got)
	}

	_, err = h.eng.RekeyTarget(t.Context(), tgt, fp, "nowhere:22")
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "10.0.0.5:2200") {
		t.Errorf("an unknown jump host: error = %v, want ErrInvalid listing the jump hosts", err)
	}
}

func TestAPITargetKeepsSSHConfigOff(t *testing.T) {
	tg := target("web", nil)
	tg.Connector.SSHConfig = false
	ct, err := connectorTarget(apiTarget(tg))
	if err != nil {
		t.Fatal(err)
	}
	if ct.SSHConfig {
		t.Error("sshConfig: false was lost in the stored copy")
	}
	// A copy stored before the field existed reads the ssh configuration
	// and treats every setting as stated.
	old := apiTarget(target("web", nil))
	old.Spec.Connector.SSHConfig, old.Spec.Connector.Defaulted = nil, nil
	ct, err = connectorTarget(old)
	if err != nil {
		t.Fatal(err)
	}
	if !ct.SSHConfig || ct.Port != 22 || ct.User != "lemano" || ct.Credential != "agent" {
		t.Errorf("old stored copy gives %+v", ct)
	}
}

func TestAPITargetCarriesProxyFieldsButNotTheCommand(t *testing.T) {
	const cmdLine = "gw-connect --token sekret-do-not-store %h"
	tg := target("web", nil)
	tg.Connector.ProxyJump = "ops@gw.example.com:2200"
	ct, err := connectorTarget(apiTarget(tg))
	if err != nil {
		t.Fatal(err)
	}
	if ct.ProxyJump != "ops@gw.example.com:2200" {
		t.Errorf("proxyJump = %q, want the target file's", ct.ProxyJump)
	}

	tg = target("web", nil)
	tg.Connector.ProxyCommand = cmdLine
	inMemory := apiTarget(tg)
	if ct, err = connectorTarget(inMemory); err != nil || ct.ProxyCommand != cmdLine {
		t.Fatalf("from a loaded file: proxyCommand %q, error %v", ct.ProxyCommand, err)
	}
	stored, err := jsonOf(inMemory)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(stored), "sekret") || !strings.Contains(string(stored), `"proxyCommand":true`) {
		t.Fatalf("stored copy = %s; want the marker and no command", stored)
	}
	var back v1alpha1.Target
	if err := json.Unmarshal(stored, &back); err != nil {
		t.Fatal(err)
	}
	if _, err := connectorTarget(back); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "-f") {
		t.Errorf("from the stored copy: error = %v, want ErrInvalid asking for the target file", err)
	}
}

// fakeHostWithErr is a registered target whose Open fails with err.
func fakeHostWithErr(err error) fake.Host {
	return fake.Host{OpenErr: err, HostKey: connector.HostKey{Type: "ssh-ed25519"}}
}

func TestConnectionProxyCommandOnHop(t *testing.T) {
	c := apiConnection(connector.Target{Host: "h", Jumps: []connector.Hop{{Host: "gw", ProxyCommand: "run-gw %h"}, {Host: "b"}}},
		connector.Resolution{SSHConfig: connector.SSHConfigRead})
	if !c.ProxyCommand {
		t.Error("a proxy command on the first jump host is not shown")
	}
	if c := apiConnection(connector.Target{Host: "h", Jumps: []connector.Hop{{Host: "gw"}}}, connector.Resolution{}); c.ProxyCommand {
		t.Error("a proxy command is shown where there is none")
	}
}

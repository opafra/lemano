// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/exitcode"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

const unknownKey = "SHA256:Qx3unknownkeyfingerprint"

// keyFake answers a pass on a host whose key is not pinned: it refuses
// unless the request accepts new keys, and then pins the key.
type keyFake struct {
	recordFake
	kmu      sync.Mutex
	accepted []bool
}

func (f *keyFake) Discover(_ context.Context, req v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
	f.kmu.Lock()
	f.accepted = append(f.accepted, req.AcceptNewHostKey)
	f.kmu.Unlock()
	if !req.AcceptNewHostKey {
		return &v1alpha1.DiscoverResponse{Results: []v1alpha1.DiscoverResult{{Target: req.Names[0],
			Error: &v1alpha1.Error{Reason: v1alpha1.ReasonHostKeyUnknown, Message: "the host key " + unknownKey + " is not pinned",
				HostKey: &v1alpha1.HostKey{Type: "ssh-ed25519", Fingerprint: unknownKey}}}}}, nil
	}
	seq := int64(0)
	return &v1alpha1.DiscoverResponse{Results: []v1alpha1.DiscoverResult{{
		Target: req.Names[0], Result: v1alpha1.PassChanged, Generation: &seq,
		HostKey: &v1alpha1.HostKey{Type: "ssh-ed25519", Fingerprint: unknownKey, NewlyPinned: true},
	}}}, nil
}

func (f *keyFake) GetObjects(context.Context, v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
	return &v1alpha1.ObjectList{}, nil
}

func keyApp(f client.Interface) *app {
	return &app{opts: Options{
		NewClient: func() (client.Interface, error) { return f, nil },
		ReadInventory: func(context.Context, []string, string, string, string) (*ansible.Result, error) {
			return &ansible.Result{Hosts: []ansible.Host{{Name: "web", Inventory: "web"}}}, nil
		},
	}}
}

// The passes around a playbook run pin on first sight, since a run cannot
// stop to ask, and say which fingerprint they pinned.
func TestRecordPinsOnFirstSightAndSaysWhich(t *testing.T) {
	f := &keyFake{}
	resp, err := keyApp(f).recordBegin(t.Context(), RecordBeginRequest{Run: RecordRun{ID: "r"}, Hosts: []string{"web"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.accepted) != 1 || !f.accepted[0] {
		t.Errorf("accepted new key: %v, want true", f.accepted)
	}
	if len(resp.Hosts) != 1 || !resp.Hosts[0].Recorded || resp.Hosts[0].PinnedKey != unknownKey {
		t.Errorf("hosts = %+v, want the pinned fingerprint", resp.Hosts)
	}
}

// A command that reads fresh refuses a host whose key is not pinned and
// not in known_hosts: reason, fingerprint and the flag in the result.
func TestFreshReadRefusesAnUnknownKey(t *testing.T) {
	f := &keyFake{}
	resp, err := keyApp(f).recordPass(t.Context(), RecordRun{}, RecordSource{RequireKnownKey: true}, "", []string{"web"}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.accepted) != 1 || f.accepted[0] {
		t.Errorf("accepted new key: %v, want false", f.accepted)
	}
	h := resp.Hosts[0]
	if h.Recorded || h.ErrorReason != v1alpha1.ReasonHostKeyUnknown || h.PinnedKey != "" ||
		!strings.Contains(h.Reason, unknownKey) || !strings.Contains(h.Fix, "--accept-new-host-key") || !strings.Contains(h.Fix, unknownKey) {
		t.Errorf("host = %+v", h)
	}
	if notReadCode([]RecordHostResult{h}) != exitcode.Identity {
		t.Errorf("exit code %d, want 4", notReadCode([]RecordHostResult{h}))
	}
	// With the flag the key is pinned and shown.
	f = &keyFake{}
	resp, _ = keyApp(f).recordPass(t.Context(), RecordRun{}, RecordSource{}, "", []string{"web"}, nil, false)
	if len(f.accepted) != 1 || !f.accepted[0] || resp.Hosts[0].PinnedKey != unknownKey {
		t.Errorf("accepted %v, host %+v", f.accepted, resp.Hosts[0])
	}
}

// lemano ansible check refuses unless given --accept-new-host-key; the
// other hosts' results and the highest code rule are unchanged.
func TestCheckRefusesAnUnknownKeyUnlessAccepted(t *testing.T) {
	for _, tt := range []struct {
		args   []string
		accept bool
	}{{[]string{"site.yml"}, false}, {[]string{"site.yml", "--accept-new-host-key"}, true}} {
		f := &keyFake{}
		a := keyApp(f)
		a.opts.Scan = func(context.Context, ansible.ScanRequest, string) (*ansible.ScanResult, error) {
			return &ansible.ScanResult{Hosts: []string{"web"}}, nil
		}
		a.opts.RunPlaybook = func(context.Context, []string, []string) (int, error) { return 0, errors.New("stop after the read") }
		_, _ = a.checkPlaybook(t.Context(), mustCheckArgs(t, tt.args))
		if len(f.accepted) != 1 || f.accepted[0] != tt.accept {
			t.Errorf("%v: accepted new key %v, want %v", tt.args, f.accepted, tt.accept)
		}
	}
}

func mustCheckArgs(t *testing.T, args []string) checkArgs {
	t.Helper()
	ca, err := splitCheckArgs(args)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func TestNotReadCodeFollowsTheHighestFailure(t *testing.T) {
	refused := RecordHostResult{Host: "a", ErrorReason: v1alpha1.ReasonHostKeyUnknown}
	busy := RecordHostResult{Host: "b", ErrorReason: v1alpha1.ReasonLockHeld}
	other := RecordHostResult{Host: "c", Reason: "no target"}
	for _, tt := range []struct {
		hosts []RecordHostResult
		want  int
	}{
		{nil, 0},
		{[]RecordHostResult{refused}, 4},
		{[]RecordHostResult{busy}, 5},
		{[]RecordHostResult{refused, busy}, 5},
		{[]RecordHostResult{refused, other}, 7},
	} {
		if got := notReadCode(tt.hosts); got != tt.want {
			t.Errorf("%+v: %d, want %d", tt.hosts, got, tt.want)
		}
	}
}

// lemano ansible gives an API error the code lemano gives its reason.
func TestExitCodeByReason(t *testing.T) {
	for reason, want := range map[v1alpha1.Reason]int{
		v1alpha1.ReasonInvalid:              2,
		v1alpha1.ReasonUnreachable:          3,
		v1alpha1.ReasonHostKeyUnknown:       4,
		v1alpha1.ReasonHostKeyChanged:       4,
		v1alpha1.ReasonFingerprintMismatch:  4,
		v1alpha1.ReasonIdentityChanged:      4,
		v1alpha1.ReasonLockHeld:             5,
		v1alpha1.ReasonIntegrity:            6,
		v1alpha1.ReasonPartial:              7,
		v1alpha1.ReasonConfirmationRequired: 9,
		v1alpha1.ReasonCanceled:             130,
		v1alpha1.ReasonNotFound:             1,
		v1alpha1.ReasonKey:                  1,
		v1alpha1.ReasonInternal:             1,
	} {
		err := errors.Join(errors.New("context"), &v1alpha1.Error{Reason: reason, Message: "x"})
		if got := exitCode(err); got != want {
			t.Errorf("%s: exit %d, want %d", reason, got, want)
		}
	}
}

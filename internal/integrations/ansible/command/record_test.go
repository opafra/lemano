// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// recordClient is a client that records the passes asked of it: each
// discover writes generation 7 with one changed object, and baselines
// are accepted.
type recordFake struct {
	client.Interface
	mu        sync.Mutex
	baselines []string
	runs      []*v1alpha1.OutsideRun
	busy      int
}

func (f *recordFake) GetTargets(context.Context, v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
	return &v1alpha1.TargetList{}, nil
}

func (f *recordFake) Discover(_ context.Context, req v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs = append(f.runs, req.Run)
	if f.busy > 0 {
		f.busy--
		return &v1alpha1.DiscoverResponse{Results: []v1alpha1.DiscoverResult{{Target: req.Names[0],
			Error: &v1alpha1.Error{Reason: v1alpha1.ReasonLockHeld, Message: "locked"}}}}, nil
	}
	seq := int64(7)
	return &v1alpha1.DiscoverResponse{Results: []v1alpha1.DiscoverResult{{
		Target: req.Names[0], Result: v1alpha1.PassChanged, Generation: &seq,
		Objects: &v1alpha1.ObjectDiff{Changed: []string{"File//etc/a"}},
	}}}, nil
}

func (f *recordFake) Baseline(_ context.Context, req v1alpha1.BaselineRequest) (*v1alpha1.BaselineResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.baselines = append(f.baselines, req.Name)
	return &v1alpha1.BaselineResponse{Target: req.Name, Set: true, Baseline: &v1alpha1.BaselineStatus{}}, nil
}

func (f *recordFake) Close() error { return nil }

func targetsFolder(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		doc := "apiVersion: lemano.dev/v1alpha1\nkind: Target\nmetadata:\n  name: " + n +
			"\nspec:\n  connector:\n    type: ssh\n    host: " + n + ".example\n"
		if err := os.WriteFile(filepath.Join(dir, n+".yaml"), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestRecordEndBaseline: the baseline moves only for a host the run
// touched, with no failed task, that Ansible reached.
func TestRecordEndBaseline(t *testing.T) {
	f := &recordFake{}
	a := &app{opts: Options{NewClient: func() (client.Interface, error) { return f, nil }}}
	changed := []ansible.TaskResult{{Name: "Deploy", Action: "ansible.builtin.copy", Args: map[string]string{"dest": "/etc/a"}, Changed: true}}
	resp, err := a.recordEnd(t.Context(), RecordEndRequest{
		Run:          RecordRun{ID: "r", Title: "site.yml"},
		RecordSource: RecordSource{Targets: targetsFolder(t, "ok", "failed", "unreachable", "skipped")},
		Baseline:     true,
		Hosts: []RecordHost{
			{Host: "ok", Tasks: changed},
			{Host: "failed", Failed: true, Tasks: changed},
			{Host: "unreachable", Unreachable: true, Tasks: changed},
			{Host: "skipped", Tasks: []ansible.TaskResult{{Name: "x", Skipped: true}}},
			{Host: "nowhere", Tasks: changed},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.baselines) != 1 || f.baselines[0] != "ok" {
		t.Errorf("baselines moved for %v, want only ok", f.baselines)
	}
	byHost := map[string]RecordHostResult{}
	for _, h := range resp.Hosts {
		byHost[h.Host] = h
	}
	if h := byHost["ok"]; !h.Recorded || !h.Baseline || h.Changed != 1 || h.Generation == nil {
		t.Errorf("ok = %+v", h)
	}
	if h := byHost["nowhere"]; h.Recorded || h.Reason == "" || h.Fix == "" {
		t.Errorf("a host with no target = %+v, want a reason and a fix", h)
	}
	for _, r := range f.runs {
		if r.Unit != "task" || r.Phase != v1alpha1.RunAfter {
			t.Errorf("run = %+v", r)
		}
	}
}

// TestCreateTargetsOff: with create_targets off, a host with no target
// is named with its fix, and no pass is asked for it, so no target is
// made.
func TestCreateTargetsOff(t *testing.T) {
	f := &recordFake{}
	off := false
	a := &app{opts: Options{
		NewClient: func() (client.Interface, error) { return f, nil },
		ReadInventory: func(context.Context, []string, string, string, string) (*ansible.Result, error) {
			return &ansible.Result{Hosts: []ansible.Host{{Name: "web", Inventory: "web"}}}, nil
		},
	}}
	resp, err := a.recordBegin(t.Context(), RecordBeginRequest{Run: RecordRun{ID: "r"},
		RecordSource: RecordSource{CreateTargets: &off}, Hosts: []string{"web"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hosts) != 1 || resp.Hosts[0].Recorded || resp.Hosts[0].Cause != "no target" || resp.Hosts[0].Fix == "" {
		t.Errorf("hosts = %+v", resp.Hosts)
	}
	if len(f.runs) != 0 {
		t.Errorf("%d passes were taken", len(f.runs))
	}
	on := true
	if _, err := a.recordBegin(t.Context(), RecordBeginRequest{Run: RecordRun{ID: "r"},
		RecordSource: RecordSource{CreateTargets: &on}, Hosts: []string{"web"}}); err != nil || len(f.runs) != 1 {
		t.Errorf("with create_targets on: %v, %d passes", err, len(f.runs))
	}
}

// noStoreFake has no store until Init makes one.
type noStoreFake struct {
	recordFake
	inits int
}

func (f *noStoreFake) GetTargets(context.Context, v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
	if f.inits == 0 {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonNotFound, Message: "no store at /d/lemano.db; create one with: lemano init"}
	}
	return &v1alpha1.TargetList{}, nil
}

func (f *noStoreFake) Init(context.Context, v1alpha1.InitRequest) (*v1alpha1.InitResponse, error) {
	f.inits++
	return &v1alpha1.InitResponse{StorePath: "/d/lemano.db", KeyPath: "/c/key", KeyCreated: true}, nil
}

// TestRecordCreatesTheStore: with no store, the first record makes one
// and says so; a store that cannot be opened is an error, and no store is
// made beside it.
func TestRecordCreatesTheStore(t *testing.T) {
	f := &noStoreFake{}
	a := &app{opts: Options{NewClient: func() (client.Interface, error) { return f, nil }}}
	resp, err := a.recordBegin(t.Context(), RecordBeginRequest{Run: RecordRun{ID: "r"},
		RecordSource: RecordSource{Targets: targetsFolder(t, "web")}, Hosts: []string{"web"}})
	if err != nil || f.inits != 1 || resp.StoreCreated == nil || resp.StoreCreated.Key != "/c/key" {
		t.Fatalf("resp %+v, err %v, inits %d", resp, err, f.inits)
	}
	locked := &lockedStoreFake{}
	a = &app{opts: Options{NewClient: func() (client.Interface, error) { return locked, nil }}}
	_, err = a.recordBegin(t.Context(), RecordBeginRequest{Run: RecordRun{ID: "r"}, Hosts: []string{"web"}})
	if err == nil || !strings.Contains(err.Error(), "LEMANO_PASSPHRASE") || locked.inits != 0 {
		t.Errorf("a passphrase store: %v, inits %d", err, locked.inits)
	}
}

// lockedStoreFake has a store that needs a passphrase nobody gave.
type lockedStoreFake struct {
	noStoreFake
}

func (f *lockedStoreFake) GetTargets(context.Context, v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
	return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: "the store is sealed by a passphrase: set LEMANO_PASSPHRASE"}
}

// TestRecordWaitsForALock: a target another command holds is tried again
// until the lock is free.
func TestRecordWaitsForALock(t *testing.T) {
	f := &recordFake{busy: 1}
	a := &app{opts: Options{NewClient: func() (client.Interface, error) { return f, nil }}}
	resp, err := a.recordBegin(t.Context(), RecordBeginRequest{Run: RecordRun{ID: "r"},
		RecordSource: RecordSource{Targets: targetsFolder(t, "web")}, Hosts: []string{"web"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Hosts) != 1 || !resp.Hosts[0].Recorded || len(f.runs) != 2 {
		t.Errorf("hosts %+v after %d tries", resp.Hosts, len(f.runs))
	}
}

// TestStoredTargetNeedsItsPasswords: the store's copy of a target that
// logs in with a password, uses a sudo password or a proxy command
// cannot be read without them.
func TestStoredTargetNeedsItsPasswords(t *testing.T) {
	for name, c := range map[string]v1alpha1.ConnectorSpec{
		"password":      {Type: "ssh", Host: "h", Password: "ansible"},
		"sudo password": {Type: "ssh", Host: "h", SudoPassword: "env"},
		"proxy command": {Type: "ssh", Host: "h", ProxyCommand: true},
	} {
		tg := v1alpha1.Target{Metadata: v1alpha1.ObjectMeta{Name: "web"}, Spec: v1alpha1.TargetSpec{Connector: c}}
		if _, err := storedTargetDoc(tg); !errors.Is(err, errNotStored) {
			t.Errorf("%s: %v, want it refused", name, err)
		}
	}
	tg := v1alpha1.Target{Metadata: v1alpha1.ObjectMeta{Name: "web"}, Spec: v1alpha1.TargetSpec{Connector: v1alpha1.ConnectorSpec{Type: "ssh", Host: "h"}}}
	if _, err := storedTargetDoc(tg); err != nil {
		t.Errorf("a key-only target: %v", err)
	}
}

// TestInventoryHostKeepsItsPasswordReferences: a host read from the
// inventory carries the references to its passwords and its proxy
// command, which the store's copy lacks.
func TestInventoryHostKeepsItsPasswordReferences(t *testing.T) {
	h := &ansible.Host{Name: "web", Inventory: "web", Address: "10.0.0.1", Password: "ansible://web?inventory=/i", //nolint:gosec // G101: references, not passwords
		SudoPassword: "ansible://web?inventory=/i", ProxyCommand: "nc %h %p"}
	doc := targetDoc("web", nil, ansible.HostSettings(h), nil)
	conn := doc["spec"].(map[string]any)["connector"].(map[string]any)
	for _, k := range []string{"password", "sudoPassword", "proxyCommand"} {
		if s, _ := conn[k].(string); s == "" || strings.Contains(s, "secret") {
			t.Errorf("%s = %v", k, conn[k])
		}
	}
}

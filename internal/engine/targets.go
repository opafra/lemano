// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

// apiTarget turns a loaded target into its API form, without status. This
// is also the copy the store keeps.
func apiTarget(t targets.Target) v1alpha1.Target {
	c := t.Connector
	to := c.Timeouts.WithDefaults()
	out := v1alpha1.Target{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindTarget},
		Metadata: v1alpha1.ObjectMeta{Name: t.Name},
		Spec: v1alpha1.TargetSpec{Connector: v1alpha1.ConnectorSpec{
			Type: c.Type, Host: c.Host, Port: c.Port, User: c.User, Credential: c.Credential,
			Timeouts: v1alpha1.Timeouts{
				Connect: to.Connect.String(), Command: to.Command.String(), Pass: to.Pass.String(),
			},
			Privilege: cmp.Or(c.Privilege, targets.PrivilegeRoot),
			Defaulted: slices.Clone(c.Defaulted),
		}},
	}
	if !c.SSHConfig {
		off := false
		out.Spec.Connector.SSHConfig = &off
	}
	out.Spec.Connector.Password = refKind(c.Password)
	out.Spec.Connector.SudoPassword = refKind(c.SudoPassword)
	out.Spec.Connector.ProxyJump = c.ProxyJump
	out.Spec.Connector.HostKey = slices.Clone(c.HostKey)
	if cmd := strings.TrimSpace(c.ProxyCommand); cmd != "" && cmd != connector.NoProxy {
		out.Spec.Connector.ProxyCommand = true
		out.Spec.Connector.ProxyCommandLine = c.ProxyCommand
	}
	if len(t.Labels) > 0 {
		out.Metadata.Labels = maps.Clone(t.Labels)
	}
	d := t.Discovery
	out.Spec.Discovery = &v1alpha1.DiscoverySpec{
		Interval:             cmp.Or(d.Interval, targets.DefaultInterval).String(),
		PackageCheckInterval: cmp.Or(d.PackageCheckInterval, targets.DefaultPackageCheckInterval).String(),
		IncludePaths:         slices.Clone(d.IncludePaths), ExcludePaths: slices.Clone(d.ExcludePaths),
		ContentExcludePaths: slices.Clone(d.ContentExcludePaths),
		AcceptNotRead:       acceptAPI(d.AcceptNotRead),
		ContentLimit:        d.ContentLimit,
		AddedFileLimit:      d.AddedFileLimit,
		AddedFileCount:      d.AddedFileCount,
	}
	if u := d.UserFiles; len(u.Users) > 0 {
		out.Spec.Discovery.UserFiles = &v1alpha1.UserFiles{Users: slices.Clone(u.Users), Preset: !u.NoPreset, Paths: slices.Clone(u.Paths)}
	}
	return out
}

// acceptAPI is the API form of a target's accepted gaps.
func acceptAPI(in []targets.AcceptNotRead) []v1alpha1.AcceptNotRead {
	var out []v1alpha1.AcceptNotRead
	for _, a := range in {
		out = append(out, v1alpha1.AcceptNotRead{Reason: a.Reason, Paths: slices.Clone(a.Paths)})
	}
	return out
}

// connectorTarget turns a target's API form back into what a connector
// needs. The settings its file left out stay empty, for the user's ssh
// configuration to fill.
func connectorTarget(t v1alpha1.Target) (connector.Target, error) {
	c := t.Spec.Connector
	out := connector.Target{Name: t.Metadata.Name, Host: c.Host, Port: c.Port, User: c.User, Credential: c.Credential,
		SSHConfig: c.SSHConfig == nil || *c.SSHConfig, ProxyJump: c.ProxyJump, ProxyCommand: c.ProxyCommandLine,
		HostKeys: slices.Clone(c.HostKey)}
	if c.ProxyCommand && c.ProxyCommandLine == "" {
		// A stored copy: the command was never stored.
		return connector.Target{}, fmt.Errorf("%w: target %s is reached through the proxy command of its target file, which Lemano does not store: give the file with -f", ErrInvalid, t.Metadata.Name)
	}
	for _, d := range c.Defaulted {
		switch d {
		case targets.SettingPort:
			out.Port = 0
		case targets.SettingUser:
			out.User = ""
		case targets.SettingCredential:
			out.Credential = ""
		}
	}
	for _, d := range []struct {
		name string
		s    string
		dst  *time.Duration
	}{
		{"connect", c.Timeouts.Connect, &out.Timeouts.Connect},
		{"command", c.Timeouts.Command, &out.Timeouts.Command},
		{"pass", c.Timeouts.Pass, &out.Timeouts.Pass},
	} {
		if d.s == "" {
			continue
		}
		v, err := time.ParseDuration(d.s)
		if err != nil {
			return connector.Target{}, fmt.Errorf("target %s: %s timeout: %w", t.Metadata.Name, d.name, err)
		}
		*d.dst = v
	}
	return out, nil
}

// jsonOf encodes v as JSON.
func jsonOf(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode %T: %w", v, err)
	}
	return b, nil
}

// storedSpec reads the copy of a target the store keeps.
func storedSpec(t store.Target) (v1alpha1.Target, error) {
	var out v1alpha1.Target
	if err := json.Unmarshal(t.Spec, &out); err != nil {
		return v1alpha1.Target{}, fmt.Errorf("target %s: stored spec: %w", t.Name, err)
	}
	return out, nil
}

// condition is how the engine stores a condition on a target: the API's
// fields and the value that raised it.
type condition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason"`
	Message            string    `json:"message"`
	LastTransitionTime time.Time `json:"lastTransitionTime"`
	// Observed is the value that raised the condition: for
	// IdentityChanged, the new machine identity; for HostKeyChanged, the
	// fingerprint of the key the target presented.
	Observed string `json:"observed,omitempty"`
}

func readConditions(t store.Target) ([]condition, error) {
	var out []condition
	if len(t.Conditions) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(t.Conditions, &out); err != nil {
		return nil, fmt.Errorf("target %s: conditions: %w: %w", t.Name, store.ErrCorrupt, err)
	}
	return out, nil
}

func writeConditions(conds []condition) (json.RawMessage, error) {
	if conds == nil {
		conds = []condition{}
	}
	b, err := json.Marshal(conds)
	if err != nil {
		return nil, fmt.Errorf("encode conditions: %w", err)
	}
	return b, nil
}

func findCondition(conds []condition, typ string) (condition, bool) {
	for _, c := range conds {
		if c.Type == typ {
			return c, true
		}
	}
	return condition{}, false
}

func setCondition(conds []condition, c condition) []condition {
	out := slices.DeleteFunc(slices.Clone(conds), func(x condition) bool { return x.Type == c.Type })
	return append(out, c)
}

func removeCondition(conds []condition, typ string) []condition {
	return slices.DeleteFunc(slices.Clone(conds), func(x condition) bool { return x.Type == typ })
}

// markHostKeyChanged records on the target that it presented a host key
// other than the pinned one. While the same key keeps being presented, the
// condition keeps the time of the first refusal.
func (p *pass) markHostKeyChanged(ctx context.Context, st *store.Target, presented, jump string) error {
	conds, err := readConditions(*st)
	if err != nil {
		return err
	}
	if c, had := findCondition(conds, v1alpha1.ConditionHostKeyChanged); had && c.Observed == presented {
		return nil
	}
	msg := "the host key changed (reinstalled, or the connection is intercepted?); after checking it, pin it with: lemano target rekey " + st.Name + " --fingerprint " + presented
	if jump != "" {
		msg = "the host key of jump host " + jump + " changed (reinstalled, or the connection is intercepted?); after checking it, pin it with: lemano target rekey " + st.Name + " --jump " + jump + " --fingerprint " + presented
	}
	conds = setCondition(conds, condition{
		Type:               v1alpha1.ConditionHostKeyChanged,
		Status:             "True",
		Reason:             "HostKeyChanged",
		Message:            msg,
		LastTransitionTime: p.e.now().UTC(),
		Observed:           presented,
	})
	if st.Conditions, err = writeConditions(conds); err != nil {
		return err
	}
	return p.e.store.PutTarget(ctx, *st)
}

// clearCondition removes a condition from a stored target, if it has it.
func (e *Engine) clearCondition(ctx context.Context, st *store.Target, typ string) error {
	conds, err := readConditions(*st)
	if err != nil {
		return err
	}
	if _, had := findCondition(conds, typ); !had {
		return nil
	}
	if st.Conditions, err = writeConditions(removeCondition(conds, typ)); err != nil {
		return err
	}
	return e.store.PutTarget(ctx, *st)
}

// latestFacts returns the facts of a target's latest generation, and
// whether it has one.
func (e *Engine) latestFacts(ctx context.Context, name string) (*store.Generation, discovery.Facts, bool, error) {
	g, err := e.store.LatestGeneration(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, discovery.Facts{}, false, nil
	}
	if err != nil {
		return nil, discovery.Facts{}, false, err
	}
	f, err := generationFacts(g)
	if err != nil {
		return nil, discovery.Facts{}, false, err
	}
	return &g, f, true, nil
}

// GetTargets lists the targets the store knows, by name, keeping those
// whose declared and derived labels match sel.
func (e *Engine) GetTargets(ctx context.Context, sel targets.Selector) (*v1alpha1.TargetList, error) {
	stored, err := e.store.Targets(ctx)
	if err != nil {
		return nil, err
	}
	list := &v1alpha1.TargetList{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindTargetList},
		Items:    []v1alpha1.Target{},
	}
	for _, st := range stored {
		t, err := e.targetWithStatus(ctx, st)
		if err != nil {
			return nil, err
		}
		if !sel.Matches(targets.MergeLabels(t.Metadata.Labels, t.Status.DerivedLabels)) {
			continue
		}
		list.Items = append(list.Items, t)
	}
	return list, nil
}

// GetTarget returns one target with its status.
func (e *Engine) GetTarget(ctx context.Context, name string) (*v1alpha1.Target, error) {
	st, err := e.store.Target(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("target %s: %w: it has not been discovered", name, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	t, err := e.targetWithStatus(ctx, st)
	if err != nil {
		return nil, err
	}
	// The counts read every object of the latest generation, which a list
	// of targets does not need.
	if t.Status.LatestGeneration != nil {
		g, err := e.store.LatestGeneration(ctx, name)
		if err != nil {
			return nil, err
		}
		if t.Status.ObjectConditions, err = e.objectConditionCounts(ctx, g); err != nil {
			return nil, err
		}
	}
	return &t, nil
}

func (e *Engine) targetWithStatus(ctx context.Context, st store.Target) (v1alpha1.Target, error) {
	t, err := storedSpec(st)
	if err != nil {
		return v1alpha1.Target{}, err
	}
	status := &v1alpha1.TargetStatus{TargetUID: st.UID, Conditions: []v1alpha1.Condition{}}
	if t.Status != nil {
		// The copy of the target the store keeps carries how its last
		// discover reached it.
		status.Connection = t.Status.Connection
	}
	if st.MachineAppID != "" || st.HostKeySHA256 != "" {
		status.Identity = &v1alpha1.Identity{MachineAppID: st.MachineAppID, HostKeySHA256: st.HostKeySHA256}
	}
	g, facts, ok, err := e.latestFacts(ctx, st.Name)
	if err != nil {
		return v1alpha1.Target{}, err
	}
	if ok {
		status.LatestGeneration = &v1alpha1.GenerationRef{Seq: g.Seq, TargetUID: g.TargetUID, Hash: g.Hash.String(), CreatedAt: g.CreatedAt}
		status.Facts = apiFacts(facts)
		status.Coverage = generationCoverage(*g)
		if labels := targets.DerivedLabels(facts); len(labels) > 0 {
			status.DerivedLabels = labels
		}
		if status.Baseline, err = e.baselineStatus(ctx, st.Name); err != nil {
			return v1alpha1.Target{}, err
		}
	}
	p, err := e.store.LatestPass(ctx, st.Name)
	switch {
	case err == nil:
		status.LastPass = &v1alpha1.PassSummary{
			ID: p.ID, StartedAt: p.StartedAt, Result: v1alpha1.PassResult(p.Result),
			Privilege: string(p.Privilege), Errors: apiPassErrors(p.Errors),
		}
	case !errors.Is(err, store.ErrNotFound):
		return v1alpha1.Target{}, err
	}
	interval := storedInterval(t)
	status.Schedule = &v1alpha1.Schedule{Interval: interval.String()}
	if status.LastPass != nil {
		due := status.LastPass.StartedAt.Add(interval)
		status.Schedule.NextPassDue = &due
		status.Schedule.Overdue = e.now().After(due.Add(overdueSlack(interval)))
	}
	conds, err := readConditions(st)
	if err != nil {
		return v1alpha1.Target{}, err
	}
	for _, c := range conds {
		status.Conditions = append(status.Conditions, v1alpha1.Condition{
			Type: c.Type, Status: c.Status, Reason: c.Reason, Message: c.Message, LastTransitionTime: c.LastTransitionTime,
		})
	}
	t.Status = status
	return t, nil
}

// apiFacts turns the recorded facts into their API form.
func apiFacts(f discovery.Facts) *v1alpha1.Facts {
	out := &v1alpha1.Facts{
		MachineAppID: f.MachineAppID, HostKeySHA256: f.HostKeySHA256, Hostname: f.Hostname,
		Family: string(f.Family), Arch: f.Arch,
		Virtualization: f.Virtualization, CPUs: f.CPUs, MemoryBytes: f.MemoryBytes,
	}
	if f.SSH != nil {
		out.SSH = &v1alpha1.SSH{PermitRootLogin: f.SSH.PermitRootLogin, Effective: f.SSH.Effective}
	}
	if f.OS != nil {
		out.OS = &v1alpha1.OS{ID: f.OS.ID, IDLike: slices.Clone(f.OS.IDLike), VersionID: f.OS.VersionID, VersionCodename: f.OS.VersionCodename, PrettyName: f.OS.PrettyName}
		if out.OS.IDLike == nil {
			out.OS.IDLike = []string{}
		}
	}
	if f.Kernel != nil {
		out.Kernel = &v1alpha1.Kernel{Running: f.Kernel.Running, Installed: slices.Clone(f.Kernel.Installed)}
	}
	return out
}

// RekeyTarget pins the host key t presents now, if its fingerprint is
// exactly fingerprint. With jump, it pins the key of that jump host of t
// instead, reached through the hops before it.
func (e *Engine) RekeyTarget(ctx context.Context, t v1alpha1.Target, fingerprint, jump string) (*v1alpha1.RekeyResponse, error) {
	if e.rekeyer == nil {
		return nil, errors.New("rekey: no SSH connector configured")
	}
	ct, err := connectorTarget(t)
	if err != nil {
		return nil, err
	}
	name := t.Metadata.Name
	lk, err := e.locker.Acquire(ctx, name, "rekey")
	if err != nil {
		return nil, err
	}
	defer e.release(ctx, name, lk)

	if ct, _, err = e.resolve(ctx, ct); err != nil {
		return nil, err
	}
	resp := &v1alpha1.RekeyResponse{Target: name}
	if jump != "" {
		if ct, err = jumpTarget(ct, jump); err != nil {
			return nil, err
		}
		resp.Jump = ct.Address()
	}
	k, err := e.rekeyer.Rekey(ctx, ct, fingerprint)
	if err != nil {
		return nil, err
	}
	e.log.Info("host key pinned", "target", name, "jump", resp.Jump, "fingerprint", k.Fingerprint)
	// The key is pinned again: a HostKeyChanged condition is answered.
	st, err := e.store.Target(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		if err := e.clearCondition(ctx, &st, v1alpha1.ConditionHostKeyChanged); err != nil {
			return nil, err
		}
	}
	resp.HostKey = *apiHostKey(k)
	return resp, nil
}

// StoredTarget returns the copy of a target the store keeps from its last
// discover.
func (e *Engine) StoredTarget(ctx context.Context, name string) (v1alpha1.Target, error) {
	st, err := e.store.Target(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return v1alpha1.Target{}, fmt.Errorf("target %s: %w: it has not been discovered", name, ErrNotFound)
	}
	if err != nil {
		return v1alpha1.Target{}, err
	}
	return storedSpec(st)
}

// TargetFromFile returns the API form of a loaded target.
func TargetFromFile(t targets.Target) v1alpha1.Target {
	return apiTarget(t)
}

// ConfirmIdentity accepts the new machine identity of a target whose
// identity changed and gives the target a new targetUid: a new life. The
// next discover records the new facts as a generation carrying that UID.
func (e *Engine) ConfirmIdentity(ctx context.Context, name string) (*v1alpha1.ConfirmIdentityResponse, error) {
	lk, err := e.locker.Acquire(ctx, name, "confirm-identity")
	if err != nil {
		return nil, err
	}
	defer e.release(ctx, name, lk)

	st, err := e.store.Target(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("target %s: %w: it has not been discovered", name, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	conds, err := readConditions(st)
	if err != nil {
		return nil, err
	}
	c, ok := findCondition(conds, v1alpha1.ConditionIdentityChanged)
	if !ok || c.Observed == "" {
		return nil, fmt.Errorf("target %s: %w: it has no %s condition to confirm", name, ErrNotFound, v1alpha1.ConditionIdentityChanged)
	}
	resp := &v1alpha1.ConfirmIdentityResponse{
		Target: name, Previous: st.MachineAppID, Current: c.Observed,
		PreviousTargetUID: st.UID, TargetUID: newUID(),
	}
	st.MachineAppID = c.Observed
	st.UID = resp.TargetUID
	if st.Conditions, err = writeConditions(removeCondition(conds, v1alpha1.ConditionIdentityChanged)); err != nil {
		return nil, err
	}
	if err := e.store.PutTarget(ctx, st); err != nil {
		return nil, err
	}
	e.log.Info("identity confirmed", "target", name)
	return resp, nil
}

// Unlock releases a target's lock whoever holds it.
func (e *Engine) Unlock(ctx context.Context, name string) (*v1alpha1.UnlockResponse, error) {
	h, err := e.locker.ForceUnlock(ctx, name)
	if err != nil {
		return nil, err
	}
	e.log.Warn("lock released by force", "target", name, "holder", h.User+"@"+h.Hostname, "pid", h.PID, "command", h.Command)
	return &v1alpha1.UnlockResponse{Target: name, Holder: apiHolder(h)}, nil
}

// release releases a lock, logging a failure: the command's own result
// matters more than a lock that will be found stale.
func (e *Engine) release(ctx context.Context, name string, lk Lock) {
	if err := lk.Release(context.WithoutCancel(ctx)); err != nil {
		e.log.Error("release lock", "target", name, "error", err)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/exitcode"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// maxRecordInput bounds what record reads on standard input.
const maxRecordInput = 16 << 20

// recordParallel is how many hosts a record pass reads at once.
const recordParallel = 10

// defaultLockWait is how long a pass waits for a target that another
// command is reading or writing, when the request does not say.
const defaultLockWait = 5 * time.Minute

// lockPoll is how often a busy target is tried again.
const lockPoll = 2 * time.Second

// recordUnit is what a run of Ansible calls one unit of its work.
const recordUnit = "task"

// RecordRun describes the playbook run, as the callback plugin sends it.
type RecordRun struct {
	// ID identifies the run; begin and end carry the same.
	ID string `json:"id"`
	// Title says what ran: the playbook's file name.
	Title string `json:"title,omitempty"`
	// Meta is what the plugin records about the run: the playbook's path,
	// the plays, the user, the repository's commit.
	Meta map[string]string `json:"meta,omitempty"`
}

// RecordSource says where the hosts' connection settings come from.
type RecordSource struct {
	// Inventories are the run's inventory sources (its -i values), and
	// Cwd the folder it was started in, which relative sources are read
	// against. The inventory is read again with ansible-inventory.
	Inventories []string `json:"inventories,omitempty"`
	Cwd         string   `json:"cwd,omitempty"`
	// Limit is an Ansible host pattern that limits the inventory's hosts,
	// as ansible-inventory --limit takes it; empty means every host.
	Limit string `json:"limit,omitempty"`
	// VaultIDs and VaultPasswordFiles are the vault options the user gave
	// the command, passed to every Ansible command it starts. A recorded
	// run does not use them: Ansible runs there, and Lemano reads the
	// inventory with the environment Ansible has.
	VaultIDs           []string `json:"vaultIds,omitempty"`
	VaultPasswordFiles []string `json:"vaultPasswordFiles,omitempty"`
	// Targets is a folder of target files to use instead of the
	// inventory.
	Targets string `json:"targets,omitempty"`
	// CreateTargets gives a host with no target one, named as the import
	// names it; nil means true.
	CreateTargets *bool `json:"createTargets,omitempty"`
	// LockWait is how many seconds a pass waits for a target another
	// command holds; 0 means five minutes.
	LockWait int `json:"lockWait,omitempty"`
	// RequireKnownKey refuses a host whose key is neither pinned nor in
	// the user's known_hosts files, instead of pinning it on first
	// sight. A playbook run cannot stop to ask, so the passes around one
	// leave it off; the commands that read fresh turn it on unless given
	// --accept-new-host-key.
	RequireKnownKey bool `json:"-"`
}

// query returns what ansible-inventory is asked for the source.
func (s RecordSource) query() ansible.Query {
	return ansible.Query{Inventories: s.Inventories, Limit: s.Limit, VaultIDs: s.VaultIDs, VaultPasswordFiles: s.VaultPasswordFiles}
}

// RecordBeginRequest is what record begin reads on standard input.
type RecordBeginRequest struct {
	Run RecordRun `json:"run"`
	RecordSource
	// Hosts are the inventory names of the play's hosts.
	Hosts []string `json:"hosts"`
}

// RecordHost is one host's results, as record end reads them.
type RecordHost struct {
	Host string `json:"host"`
	// Failed is set when a task failed on the host; Unreachable when
	// Ansible could not reach it.
	Failed      bool                 `json:"failed,omitempty"`
	Unreachable bool                 `json:"unreachable,omitempty"`
	Tasks       []ansible.TaskResult `json:"tasks,omitempty"`
}

// RecordEndRequest is what record end reads on standard input.
type RecordEndRequest struct {
	Run RecordRun `json:"run"`
	RecordSource
	Hosts []RecordHost `json:"hosts"`
	// Baseline moves the baseline of each host the run touched without a
	// failure to the generation read after it.
	Baseline bool `json:"baseline,omitempty"`
}

// RecordResponse is what record begin and end print on standard output.
type RecordResponse struct {
	Hosts []RecordHostResult `json:"hosts"`
	// StoreCreated is set when there was no store and this command
	// created one, as lemano init does.
	StoreCreated *StoreCreated `json:"storeCreated,omitempty"`
}

// StoreCreated names the store a command created and its key file.
type StoreCreated struct {
	Store string `json:"store"`
	Key   string `json:"key,omitempty"`
}

// targetsOrNewStore lists the targets the store knows. When there is no
// store at all, it creates one first, as lemano init does, and says so; a
// store that exists and cannot be opened (a passphrase that is not set)
// is an error, and no other store is ever made beside it.
func targetsOrNewStore(ctx context.Context, c client.Interface) (*v1alpha1.TargetList, *StoreCreated, error) {
	list, err := c.GetTargets(ctx, v1alpha1.GetTargetsRequest{})
	var ae *v1alpha1.Error
	if err == nil || !errors.As(err, &ae) || ae.Reason != v1alpha1.ReasonNotFound || !strings.Contains(ae.Message, "no store") {
		return list, nil, err
	}
	ir, err := c.Init(ctx, v1alpha1.InitRequest{})
	if err != nil {
		return nil, nil, err
	}
	made := &StoreCreated{Store: ir.StorePath, Key: ir.KeyPath}
	list, err = c.GetTargets(ctx, v1alpha1.GetTargetsRequest{})
	return list, made, err
}

// RecordHostResult is the outcome of the pass on one host.
type RecordHostResult struct {
	Host string `json:"host"`
	// Target is the host's target; empty when it has none.
	Target string `json:"target,omitempty"`
	// Recorded is set when the pass read the host whole or in part:
	// Result says which.
	Recorded bool                `json:"recorded"`
	Result   v1alpha1.PassResult `json:"result,omitempty"`
	// Created is set when the target was made for this run.
	Created bool `json:"created,omitempty"`
	// Generation is the generation the pass wrote, with what it holds;
	// NothingChanged is set when the pass found nothing changed and wrote
	// none.
	Generation     *int64 `json:"generation,omitempty"`
	Added          int    `json:"added,omitempty"`
	Removed        int    `json:"removed,omitempty"`
	Changed        int    `json:"changed,omitempty"`
	NothingChanged bool   `json:"nothingChanged,omitempty"`
	// Changes is Added, Removed and Changed together. After a run,
	// Unmatched counts the changes attributed to the run that none of its
	// changed tasks names. That is not a finding of a fault: only files,
	// packages, services, sysctl settings, users and groups can be named
	// by a task, and a task's side effects are never named. NotAttributed
	// is set instead when the changes could not be attributed to the run
	// at all, because no complete pass was taken just before it.
	// NotAttributedKinds names the kinds whose changes were left out of
	// the run's because the pass before it did not read them whole.
	Changes            int      `json:"changes,omitempty"`
	Unmatched          int      `json:"unmatched,omitempty"`
	NotAttributed      bool     `json:"notAttributed,omitempty"`
	NotAttributedKinds []string `json:"notAttributedKinds,omitempty"`
	// Baseline is set when the baseline moved to the generation read
	// after the run.
	Baseline bool `json:"baseline,omitempty"`
	// Outcome is how the run ended on the host, after the run: ok, failed
	// or unreachable. A host that failed or was unreachable keeps its
	// baseline where it was.
	Outcome string `json:"outcome,omitempty"`
	// FullCheckNeeded is set when the package manager's full check never
	// ran whole on the host: the passes around a run only compare the
	// package files' metadata, so the plugin starts that first full
	// check in the background once the playbook ends.
	FullCheckNeeded bool `json:"fullCheckNeeded,omitempty"`
	// ImageFiles are the files no package owns that the pass found made
	// and last changed before the host's first boot, and BirthTimes says
	// whether the host's file system gave birth times at all. Both come
	// from the pass's volatile values, which are never stored: a check
	// reads them from its own fresh pass.
	ImageFiles []string `json:"imageFiles,omitempty"`
	BirthTimes bool     `json:"birthTimes,omitempty"`
	// FirstBoot is the time of the host's first boot the pass read, in
	// seconds; 0 when nothing marks it. Volatile too.
	FirstBoot int64 `json:"firstBoot,omitempty"`
	// Containers is what the host's container engine listed, volatile.
	Containers *ansible.ContainerFacts `json:"containers,omitempty"`
	// Reason says why the host was not recorded, or what went wrong;
	// Fix what to do about it, when there is something to do.
	Reason string `json:"reason,omitempty"`
	Fix    string `json:"fix,omitempty"`
	// Cause is the reason in a few words, for a one-line report:
	// "host key changed", "unreachable", "not an SSH host".
	Cause string `json:"cause,omitempty"`
	// Notes say what could not be used, such as a known_hosts file that
	// cannot be parsed, on a host that was recorded all the same.
	Notes []string `json:"notes,omitempty"`
	// ErrorReason is the reason of the pass's error, when it failed: the
	// exit code of a command that read the host follows from it.
	ErrorReason v1alpha1.Reason `json:"errorReason,omitempty"`
	// PinnedKey is the fingerprint of the host key the pass pinned on
	// first sight, so that it is shown.
	PinnedKey string `json:"pinnedKey,omitempty"`
}

func (a *app) recordCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:    "record",
		Short:  "Record a playbook run: called by the lemano.lemano.record callback plugin",
		Hidden: true,
		Args:   exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("record needs a subcommand: begin or end")
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "begin",
		Short: "Read the play's hosts before the run",
		Long: `Read a JSON request on standard input and take a pass on the target of
each host before the playbook changes it; print the result as JSON. The
lemano.lemano.record callback plugin runs this; it is not meant to be run
by hand.`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			var req RecordBeginRequest
			if err := readRequest(a.opts.Stdin, &req); err != nil {
				return err
			}
			resp, err := a.recordBegin(cmd.Context(), req)
			if err != nil {
				return err
			}
			return printObject(cmd.OutOrStdout(), outputJSON, resp)
		},
	}, &cobra.Command{
		Use:   "end",
		Short: "Read the hosts after the run, with what each task changed",
		Long: `Read a JSON request on standard input and take a pass on the target of
each host after the playbook, attributing what changed to its tasks;
move the baseline of each host the run touched without a failure, when
asked; print the result as JSON. The lemano.lemano.record callback plugin
runs this; it is not meant to be run by hand.`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			var req RecordEndRequest
			if err := readRequest(a.opts.Stdin, &req); err != nil {
				return err
			}
			resp, err := a.recordEnd(cmd.Context(), req)
			if err != nil {
				return err
			}
			return printObject(cmd.OutOrStdout(), outputJSON, resp)
		},
	})
	return cmd
}

func readRequest(r io.Reader, v any) error {
	b, err := io.ReadAll(io.LimitReader(r, maxRecordInput+1))
	if err != nil {
		return fmt.Errorf("read the request: %w", err)
	}
	if len(b) > maxRecordInput {
		return usagef("the request is larger than %d bytes", maxRecordInput)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return usagef("the request is not valid JSON: %v", err)
	}
	return nil
}

// recordClient returns the client of the store.
func (a *app) recordClient() (client.Interface, error) {
	if a.opts.NewClient != nil {
		return a.opts.NewClient()
	}
	return client.NewLocal(client.Options{
		EngineVersion: a.opts.Version,
		Logger:        slog.New(slog.NewTextHandler(a.opts.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
}

func (a *app) recordBegin(ctx context.Context, req RecordBeginRequest) (*RecordResponse, error) {
	return a.recordPass(ctx, req.Run, req.RecordSource, v1alpha1.RunBefore, req.Hosts, nil, false)
}

func (a *app) recordEnd(ctx context.Context, req RecordEndRequest) (*RecordResponse, error) {
	hosts := make([]string, len(req.Hosts))
	byHost := map[string]RecordHost{}
	for i, h := range req.Hosts {
		hosts[i] = h.Host
		byHost[h.Host] = h
	}
	return a.recordPass(ctx, req.Run, req.RecordSource, v1alpha1.RunAfter, hosts, byHost, req.Baseline)
}

// plannedHost is a host the pass will read, with its target file.
type plannedHost struct {
	host, target string
	doc          map[string]any
	created      bool
	// address and port are where the host is reached, for its host key.
	address string
	port    int
	// notes say what could not be read about the host's key.
	notes []string
}

// recordPass takes the pass of a run's phase on the targets of hosts: one
// discover request for all of them before the run, one per host after it,
// since each host has hints of its own. An empty phase takes plain passes,
// which record no run.
func (a *app) recordPass(ctx context.Context, run RecordRun, src RecordSource, phase string, hosts []string,
	results map[string]RecordHost, baseline bool,
) (*RecordResponse, error) {
	c, err := a.recordClient()
	if err != nil {
		return nil, storeError(err)
	}
	defer func() { _ = c.Close() }()
	list, made, err := targetsOrNewStore(ctx, c)
	if err != nil {
		return nil, storeError(err)
	}
	stored := list.Items
	dir, err := os.MkdirTemp("", "lemano-ansible-record-")
	if err != nil {
		return nil, fmt.Errorf("make a folder for the targets: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	resp := &RecordResponse{Hosts: []RecordHostResult{}, StoreCreated: made}
	var plan []plannedHost
	if src.Targets != "" {
		plan, resp.Hosts, err = planFromFolder(ctx, src.Targets, hosts)
	} else {
		plan, resp.Hosts, err = a.planFromInventory(ctx, src, hosts, stored)
	}
	if err != nil {
		return nil, err
	}
	folder := src.Targets
	if folder == "" {
		folder = dir
		var kept []plannedHost
		for _, p := range plan {
			if err := writeTarget(dir, p.target, p.doc); err != nil {
				resp.Hosts = append(resp.Hosts, RecordHostResult{Host: p.host, Target: p.target, Reason: err.Error()})
				continue
			}
			kept = append(kept, p)
		}
		plan = kept
	}
	if len(plan) == 0 {
		return withCauses(resp), nil
	}
	seedHostKeys(ctx, plan)

	out := v1alpha1.OutsideRun{Tool: ansible.RecordTool, ID: run.ID, Phase: phase, Title: run.Title, Unit: recordUnit, Meta: run.Meta}
	wait := defaultLockWait
	if src.LockWait > 0 {
		wait = time.Duration(src.LockWait) * time.Second
	}
	got := make([]RecordHostResult, len(plan))
	var wg sync.WaitGroup
	sem := make(chan struct{}, recordParallel)
	for i, p := range plan {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			o := out
			h := results[p.host]
			if phase == v1alpha1.RunAfter {
				o.Hints = ansible.Hints(h.Tasks)
				o.Outcome = hostOutcome(h)
			}
			run := &o
			if phase == "" {
				// A plain pass, which no run is recorded with.
				run = nil
			}
			res := discoverWaiting(ctx, c, folder, p, run, wait, !src.RequireKnownKey)
			res.Created = p.created && res.Recorded
			res.Notes = p.notes
			res.Outcome = o.Outcome
			if phase == v1alpha1.RunAfter && baseline && res.Reason == "" && movesBaseline(h, res.Result) {
				b, err := c.Baseline(ctx, v1alpha1.BaselineRequest{Name: p.target, Seq: res.Generation})
				if err != nil {
					res.Reason = "baseline not moved: " + errorText(err)
				} else {
					res.Baseline = b.Baseline != nil
				}
			}
			got[i] = res
		})
	}
	wg.Wait()
	resp.Hosts = append(resp.Hosts, got...)
	return withCauses(resp), nil
}

// withCauses gives each host's reason its short form.
func withCauses(resp *RecordResponse) *RecordResponse {
	for i := range resp.Hosts {
		if r := resp.Hosts[i].Reason; r != "" {
			resp.Hosts[i].Cause = causeOf(r)
		}
	}
	return resp
}

// causeOf says a reason in a few words.
func causeOf(reason string) string {
	l := strings.ToLower(reason)
	for _, c := range []struct{ match, cause string }{
		{"host key changed", "host key changed"},
		{"host key not pinned", "host key not pinned"},
		{"busy", "busy"},
		{"not an ssh host", "not an SSH host"},
		{"not in the inventory", "added during the run, no target"},
		{"no target", "no target"},
		{"baseline not moved", "baseline not moved"},
		{"password", "login failed"},
		{"authenticat", "login failed"},
		{"unreachable", "unreachable"},
		{"connect", "unreachable"},
		{"interrupted", "interrupted"},
	} {
		if strings.Contains(l, c.match) {
			return c.cause
		}
	}
	short, _, _ := strings.Cut(reason, ":")
	if len(short) > 40 {
		short = short[:40]
	}
	return short
}

// hostOutcome says how Ansible ended on a host: unreachable, failed (a
// task failed or a fatal error stopped it) or ok.
func hostOutcome(h RecordHost) string {
	switch {
	case h.Unreachable:
		return v1alpha1.RunOutcomeUnreachable
	case h.Failed:
		return v1alpha1.RunOutcomeFailed
	}
	return v1alpha1.RunOutcomeOK
}

// movesBaseline reports whether a host's baseline moves after the run:
// the run ran at least one task on it that was not skipped, none failed,
// Ansible reached it, and the pass after read it whole.
func movesBaseline(h RecordHost, result v1alpha1.PassResult) bool {
	return !h.Failed && !h.Unreachable && touched(h.Tasks) &&
		(result == v1alpha1.PassChanged || result == v1alpha1.PassUnchanged)
}

// discoverWaiting takes the pass on one host, waiting while another
// command holds the target's lock, up to wait.
func discoverWaiting(ctx context.Context, c client.Interface, folder string, p plannedHost, run *v1alpha1.OutsideRun, wait time.Duration, acceptNewKey bool) RecordHostResult {
	deadline := time.Now().Add(wait)
	for {
		r, err := c.Discover(ctx, v1alpha1.DiscoverRequest{
			Filename: folder, Names: []string{p.target}, Run: run, AcceptNewHostKey: acceptNewKey,
		})
		if err != nil {
			return RecordHostResult{Host: p.host, Target: p.target, Reason: errorText(err), ErrorReason: apiReason(err)}
		}
		if len(r.Results) != 1 {
			return RecordHostResult{Host: p.host, Target: p.target, Reason: "no pass was taken"}
		}
		res := r.Results[0]
		if res.Error != nil && res.Error.Reason == v1alpha1.ReasonLockHeld && time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return RecordHostResult{Host: p.host, Target: p.target, Reason: "interrupted"}
			case <-time.After(lockPoll):
			}
			continue
		}
		return hostResult(p.host, res)
	}
}

// touched reports whether the run ran any task on the host that was not
// skipped.
func touched(tasks []ansible.TaskResult) bool {
	for _, t := range tasks {
		if !t.Skipped {
			return true
		}
	}
	return false
}

func hostResult(host string, r v1alpha1.DiscoverResult) RecordHostResult {
	out := RecordHostResult{Host: host, Target: r.Target, Result: r.Result, Generation: r.Generation}
	switch r.Result {
	case v1alpha1.PassChanged, v1alpha1.PassUnchanged, v1alpha1.PassPartial:
		out.Recorded = true
	}
	if r.Objects != nil && r.Generation != nil {
		out.Added, out.Removed, out.Changed = len(r.Objects.Added), len(r.Objects.Removed), len(r.Objects.Changed)
		out.Changes = out.Added + out.Removed + out.Changed
	}
	if a := r.Attribution; a != nil && out.Changes > 0 {
		if a.Run > 0 {
			out.Unmatched = max(a.Run-a.Named, 0)
		} else {
			out.NotAttributed = true
		}
		out.NotAttributedKinds = r.RunNotAttributedKinds
	}
	out.NothingChanged = r.Result == v1alpha1.PassUnchanged
	out.FullCheckNeeded = out.Recorded && r.PackageCheck != nil && r.PackageCheck.LastFull == nil
	if out.Recorded && r.Volatile != nil {
		switch t := r.Volatile.Facts["firstBoot"].(type) {
		case int64:
			out.FirstBoot = t
		case float64:
			out.FirstBoot = int64(t)
		}
		if raw, ok := r.Volatile.Facts["containers"]; ok {
			if b, err := json.Marshal(raw); err == nil {
				var c ansible.ContainerFacts
				if json.Unmarshal(b, &c) == nil && c.Engine != "" {
					out.Containers = &c
				}
			}
		}
		for id, v := range r.Volatile.Objects {
			p, ok := strings.CutPrefix(id, "File/")
			if !ok {
				continue
			}
			if _, has := v["birthTime"]; has {
				out.BirthTimes = true
			}
			if b, _ := v["beforeFirstBoot"].(bool); b {
				out.ImageFiles = append(out.ImageFiles, p)
			}
		}
		sort.Strings(out.ImageFiles)
	}
	if r.HostKey != nil && r.HostKey.NewlyPinned {
		out.PinnedKey = r.HostKey.Fingerprint
	}
	if r.Error != nil {
		out.Reason, out.Fix = passFailure(r.Target, r.Error)
		out.ErrorReason = r.Error.Reason
	}
	return out
}

// passFailure says why a pass failed and what to do about it.
func passFailure(target string, e *v1alpha1.Error) (reason, fix string) {
	reason = e.Message
	switch {
	case e.Reason == v1alpha1.ReasonHostKeyUnknown:
		if e.HostKey != nil && !strings.Contains(reason, e.HostKey.Fingerprint) {
			reason += " (key " + e.HostKey.Fingerprint + ")"
		}
		return "host key not pinned: " + reason, exitcode.Hint(e)
	case e.Reason == v1alpha1.ReasonHostKeyUnexpected:
		return "host key not as expected: " + reason, exitcode.Hint(e)
	case e.Reason == v1alpha1.ReasonLockHeld:
		return "busy: another command still holds the target's lock", "run the playbook again, or see lemano unlock " + target
	case strings.Contains(strings.ToLower(e.Message), "host key") && strings.Contains(strings.ToLower(e.Message), "changed"),
		strings.Contains(strings.ToLower(e.Message), "does not match"):
		return "host key changed: " + e.Message, "if the new key is right, run lemano target rekey " + target
	case strings.Contains(strings.ToLower(e.Message), "unreachable"), strings.Contains(strings.ToLower(e.Message), "connect"):
		return "unreachable: " + e.Message, ""
	}
	return reason, ""
}

// storeError explains a store that cannot be opened.
func storeError(err error) error {
	return &explainedError{err: err, msg: fmt.Sprintf("the store cannot be opened (%s): set LEMANO_PASSPHRASE or keep the key file in place, "+
		"run lemano init once, or set LEMANO_STORE for another store", errorText(err))}
}

// explainedError says more than the error it wraps, which stays in the
// chain: the exit code and the reason of an API error are kept.
type explainedError struct {
	err error
	msg string
}

func (e *explainedError) Error() string { return e.msg }
func (e *explainedError) Unwrap() error { return e.err }

// apiReason is the reason of an error of the API in err's chain, or "".
func apiReason(err error) v1alpha1.Reason {
	var ae *v1alpha1.Error
	if errors.As(err, &ae) {
		return ae.Reason
	}
	return ""
}

func errorText(err error) string {
	var ae *v1alpha1.Error
	if errors.As(err, &ae) {
		return ae.Message
	}
	return err.Error()
}

// planFromFolder maps hosts to the targets of a folder of target files.
func planFromFolder(ctx context.Context, folder string, hosts []string) ([]plannedHost, []RecordHostResult, error) {
	known, err := ansible.LoadTargets(ctx, folder)
	if err != nil {
		return nil, nil, err
	}
	mapped, missing := ansible.HostTargets(hosts, known)
	var plan []plannedHost
	for _, m := range mapped {
		plan = append(plan, plannedHost{host: m[0], target: m[1]})
	}
	var skipped []RecordHostResult
	for _, h := range missing {
		skipped = append(skipped, RecordHostResult{Host: h, Reason: "no target in the targets folder", Fix: "add one, or leave the targets option unset"})
	}
	return plan, skipped, nil
}

// planFromInventory reads the run's inventory and gives each host its
// connection settings from it, with the same mapping as the import, and
// its discovery settings and name from its target when it has one. A
// host the inventory does not have (one added during the run) keeps its
// stored target, when it has one.
func (a *app) planFromInventory(ctx context.Context, src RecordSource, hosts []string, stored []v1alpha1.Target) ([]plannedHost, []RecordHostResult, error) {
	cwd := src.Cwd
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	home, _ := os.UserHomeDir()
	readInventory := a.opts.ReadInventory
	if readInventory == nil {
		readInventory = ansible.RunInventory
	}
	inv, err := readInventory(ctx, src.query(), cwd, home)
	if err != nil {
		return nil, nil, fmt.Errorf("read the run's inventory: %w", err)
	}
	if hosts == nil {
		// No host named: every host of the inventory.
		for _, h := range inv.Hosts {
			hosts = append(hosts, h.Inventory)
		}
		for _, s := range inv.Skipped {
			hosts = append(hosts, s.Host)
		}
	}
	byInv := map[string]*ansible.Host{}
	for i := range inv.Hosts {
		byInv[inv.Hosts[i].Inventory] = &inv.Hosts[i]
	}
	skips := map[string]ansible.Skip{}
	for _, s := range inv.Skipped {
		skips[s.Host] = s
	}
	byName := map[string]v1alpha1.Target{}
	for _, t := range stored {
		byName[t.Metadata.Name] = t
	}
	create := src.CreateTargets == nil || *src.CreateTargets
	var plan []plannedHost
	var skipped []RecordHostResult
	for _, host := range hosts {
		var st *v1alpha1.Target
		if mapped, _ := ansible.HostTargets([]string{host}, stored); len(mapped) == 1 {
			t := byName[mapped[0][1]]
			st = &t
		}
		if s, ok := skips[host]; ok {
			r := RecordHostResult{Host: host, Reason: s.Reason}
			if s.Kind == ansible.SkipNotSSH {
				r.Reason = "not an SSH host: " + s.Reason
			}
			if strings.Contains(s.Reason, "no vault secrets found") {
				r.Fix = ansible.VaultHint
			}
			skipped = append(skipped, r)
			continue
		}
		h, ok := byInv[host]
		switch {
		case !ok && st == nil:
			skipped = append(skipped, RecordHostResult{Host: host,
				Reason: "not in the inventory (added during the run) and no target", Fix: "add it to the inventory"})
			continue
		case !ok:
			doc, err := storedTargetDoc(*st)
			if err != nil {
				skipped = append(skipped, RecordHostResult{Host: host, Target: st.Metadata.Name, Reason: err.Error(),
					Fix: "add it to the inventory, or set the targets option to the folder of its target file"})
				continue
			}
			plan = append(plan, plannedHost{host: host, target: st.Metadata.Name, doc: doc,
				address: st.Spec.Connector.Host, port: st.Spec.Connector.Port})
			continue
		case st == nil && !create:
			skipped = append(skipped, RecordHostResult{Host: host, Reason: "no target",
				Fix: "set create_targets, or run lemano ansible import"})
			continue
		}
		p := plannedHost{host: host, target: h.Name, address: h.Address, port: h.Port, created: st == nil}
		labels := ansible.HostLabels(h)
		var disc *v1alpha1.DiscoverySpec
		if st != nil {
			p.target, labels, disc = st.Metadata.Name, st.Metadata.Labels, st.Spec.Discovery
		}
		// The inventory's user files win over those of the store's copy.
		uf := ansible.UserFilesSettings(h.UserFiles)
		if uf == nil && disc != nil {
			uf = ansible.UserFilesSettings(disc.UserFiles)
		}
		p.doc = targetDoc(p.target, labels, ansible.HostSettings(h), disc, uf)
		plan = append(plan, p)
	}
	return plan, skipped, nil
}

// recordMarker starts the temporary target files.
const recordMarker = `# Generated by "lemano ansible record". A temporary target file, removed after the pass.`

// errNotStored says why a target cannot be read from the store's copy.
var errNotStored = errors.New("the store does not keep its password references or proxy command, and the inventory does not have the host")

// storedTargetDoc builds a target file from the store's copy of t,
// leaving out the settings its own file left out, so that the user's ssh
// configuration fills them as it did. A target that needs a password or
// a proxy command cannot be read from it.
func storedTargetDoc(t v1alpha1.Target) (map[string]any, error) {
	c := t.Spec.Connector
	if c.Password != "" || c.SudoPassword != "" || c.ProxyCommand {
		return nil, fmt.Errorf("target %s: %w", t.Metadata.Name, errNotStored)
	}
	conn := map[string]any{"type": c.Type, "host": c.Host, "timeouts": c.Timeouts}
	defaulted := map[string]bool{}
	for _, d := range c.Defaulted {
		defaulted[d] = true
	}
	if !defaulted["port"] && c.Port != 0 {
		conn["port"] = c.Port
	}
	if !defaulted["user"] && c.User != "" {
		conn["user"] = c.User
	}
	if !defaulted["credential"] && c.Credential != "" {
		conn["credential"] = c.Credential
	}
	if c.Privilege != "" {
		conn["privilege"] = c.Privilege
	}
	if c.SSHConfig != nil {
		conn["sshConfig"] = *c.SSHConfig
	}
	if c.ProxyJump != "" {
		conn["proxyJump"] = c.ProxyJump
	}
	if len(c.HostKey) > 0 {
		conn["hostKey"] = c.HostKey
	}
	var uf map[string]any
	if t.Spec.Discovery != nil {
		uf = ansible.UserFilesSettings(t.Spec.Discovery.UserFiles)
	}
	return targetDoc(t.Metadata.Name, t.Metadata.Labels, conn, t.Spec.Discovery, uf), nil
}

// targetDoc builds a target file's document. The discovery settings are
// the stored target's, all of them as its API form encodes them, so that a
// setting added to the API later is carried without a change here; the
// user files of the inventory, when it gives some, win over the stored
// ones.
func targetDoc(name string, labels map[string]string, conn map[string]any, d *v1alpha1.DiscoverySpec, userFiles map[string]any) map[string]any {
	spec := map[string]any{"connector": conn}
	if disc := discoveryDoc(d, userFiles); disc != nil {
		spec["discovery"] = disc
	}
	meta := map[string]any{"name": name}
	if len(labels) > 0 {
		meta["labels"] = labels
	}
	return map[string]any{"apiVersion": v1alpha1.APIVersion, "kind": v1alpha1.KindTarget, "metadata": meta, "spec": spec}
}

// discoveryDoc returns the spec.discovery of a target file from the
// stored copy of the settings and the user files of the inventory, which
// replace the stored ones; nil when there is neither.
func discoveryDoc(d *v1alpha1.DiscoverySpec, userFiles map[string]any) map[string]any {
	if d == nil && userFiles == nil {
		return nil
	}
	disc := map[string]any{}
	if d != nil {
		// The API form is the target file's form: the same names and
		// shapes, with the defaults applied.
		b, err := json.Marshal(d)
		if err == nil {
			err = json.Unmarshal(b, &disc)
		}
		if err != nil {
			// A spec of plain values always encodes; were it not so, the
			// loader's defaults apply.
			disc = map[string]any{}
		}
		// A limit of zero is the default, not a value to state.
		if v, ok := disc["contentLimit"].(float64); ok && v == 0 {
			delete(disc, "contentLimit")
		}
	}
	if userFiles != nil {
		disc["userFiles"] = userFiles
	}
	return disc
}

// writeTarget writes a target file into dir. JSON is YAML: the loader
// reads it as any target file. The first line marks a generated file,
// which may carry the import's labels.
func writeTarget(dir, name string, doc map[string]any) error {
	b, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("target %s: %w", name, err)
	}
	b = append([]byte(recordMarker+"\n"), b...)
	return os.WriteFile(filepath.Join(dir, name+".yaml"), b, 0o600)
}

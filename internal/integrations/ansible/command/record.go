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

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// maxRecordInput bounds what record reads on standard input.
const maxRecordInput = 16 << 20

// recordParallel is how many hosts a record pass reads at once.
const recordParallel = 10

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

// RecordBeginRequest is what record begin reads on standard input.
type RecordBeginRequest struct {
	Run RecordRun `json:"run"`
	// Hosts are the inventory names of the play's hosts.
	Hosts []string `json:"hosts"`
	// Targets is a folder of target files; empty means the copies of the
	// targets the store keeps.
	Targets string `json:"targets,omitempty"`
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
	Run     RecordRun    `json:"run"`
	Hosts   []RecordHost `json:"hosts"`
	Targets string       `json:"targets,omitempty"`
	// Baseline moves the baseline of each host the run touched without a
	// failure to the generation read after it.
	Baseline bool `json:"baseline,omitempty"`
}

// RecordResponse is what record begin and end print on standard output.
type RecordResponse struct {
	Hosts []RecordHostResult `json:"hosts"`
	// Missing lists the hosts that have no target.
	Missing []string `json:"missing,omitempty"`
}

// RecordHostResult is the outcome of the pass on one host.
type RecordHostResult struct {
	Host       string              `json:"host"`
	Target     string              `json:"target"`
	Result     v1alpha1.PassResult `json:"result,omitempty"`
	Generation *int64              `json:"generation,omitempty"`
	// Baseline is set when the baseline moved to the generation read
	// after the run.
	Baseline bool   `json:"baseline,omitempty"`
	Error    string `json:"error,omitempty"`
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

// recordClient returns the client of the store, made on first use.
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
	return a.recordPass(ctx, req.Run, v1alpha1.RunBefore, req.Hosts, req.Targets, nil, false)
}

func (a *app) recordEnd(ctx context.Context, req RecordEndRequest) (*RecordResponse, error) {
	hosts := make([]string, len(req.Hosts))
	byHost := map[string]RecordHost{}
	for i, h := range req.Hosts {
		hosts[i] = h.Host
		byHost[h.Host] = h
	}
	return a.recordPass(ctx, req.Run, v1alpha1.RunAfter, hosts, req.Targets, byHost, req.Baseline)
}

// recordPass takes the pass of a run's phase on the targets of hosts:
// one discover request per host for the pass after the run, since each
// host has hints of its own, and one for all of them before it.
func (a *app) recordPass(ctx context.Context, run RecordRun, phase string, hosts []string, folder string,
	results map[string]RecordHost, baseline bool,
) (*RecordResponse, error) {
	c, err := a.recordClient()
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	known, err := knownTargets(ctx, c, folder)
	if err != nil {
		return nil, err
	}
	mapped, missing := ansible.HostTargets(hosts, known)
	resp := &RecordResponse{Hosts: []RecordHostResult{}, Missing: missing}
	if len(mapped) == 0 {
		return resp, nil
	}
	byName := map[string]v1alpha1.Target{}
	for _, t := range known {
		byName[t.Metadata.Name] = t
	}
	files := folder
	if folder == "" {
		dir, err := os.MkdirTemp("", "lemano-ansible-record-")
		if err != nil {
			return nil, fmt.Errorf("make a folder for the targets: %w", err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		files = dir
	}
	var names []string
	hostOf := map[string]string{}
	for _, m := range mapped {
		host, name := m[0], m[1]
		if folder == "" {
			if err := writeStoredTarget(files, byName[name]); err != nil {
				resp.Hosts = append(resp.Hosts, RecordHostResult{Host: host, Target: name, Error: err.Error()})
				continue
			}
		}
		names = append(names, name)
		hostOf[name] = host
	}
	out := v1alpha1.OutsideRun{Tool: ansible.RecordTool, ID: run.ID, Phase: phase, Title: run.Title, Meta: run.Meta}
	if phase == v1alpha1.RunBefore {
		if len(names) == 0 {
			return resp, nil
		}
		r, err := c.Discover(ctx, v1alpha1.DiscoverRequest{Filename: files, Names: names, Run: &out, Parallel: recordParallel})
		if err != nil {
			return nil, err
		}
		for _, res := range r.Results {
			resp.Hosts = append(resp.Hosts, hostResult(hostOf[res.Target], res))
		}
		return resp, nil
	}
	// After the run, each host has its own hints: the requests run side
	// by side, at most recordParallel at once.
	type job struct {
		i    int
		name string
	}
	got := make([]RecordHostResult, len(names))
	sem := make(chan struct{}, recordParallel)
	done := make(chan job)
	for i, name := range names {
		go func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			h := results[hostOf[name]]
			o := out
			o.Hints = ansible.Hints(h.Tasks)
			res := RecordHostResult{Host: hostOf[name], Target: name}
			r, err := c.Discover(ctx, v1alpha1.DiscoverRequest{Filename: files, Names: []string{name}, Run: &o})
			switch {
			case err != nil:
				res.Error = err.Error()
			case len(r.Results) == 1:
				res = hostResult(hostOf[name], r.Results[0])
			}
			if baseline && res.Error == "" && !h.Failed && !h.Unreachable && touched(h.Tasks) &&
				(res.Result == v1alpha1.PassChanged || res.Result == v1alpha1.PassUnchanged) {
				b, err := c.Baseline(ctx, v1alpha1.BaselineRequest{Name: name, Seq: res.Generation})
				switch {
				case err != nil:
					res.Error = "baseline: " + err.Error()
				default:
					res.Baseline = b.Baseline != nil
				}
			}
			got[i] = res
			done <- job{i: i, name: name}
		}()
	}
	for range names {
		<-done
	}
	resp.Hosts = append(resp.Hosts, got...)
	return resp, nil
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
	if r.Error != nil {
		out.Error = r.Error.Message
	}
	return out
}

// knownTargets returns the targets a run's hosts are matched against: the
// targets of the folder when one is given, else those the store knows.
func knownTargets(ctx context.Context, c client.Interface, folder string) ([]v1alpha1.Target, error) {
	if folder != "" {
		return ansible.LoadTargets(ctx, folder)
	}
	list, err := c.GetTargets(ctx, v1alpha1.GetTargetsRequest{})
	if err != nil {
		return nil, err
	}
	return list.Items, nil
}

// recordMarker starts the temporary copy of a stored target.
const recordMarker = `# Generated by "lemano ansible record". A temporary copy of the target the store keeps.`

// errNotStored says why a target cannot be read from the store's copy.
var errNotStored = errors.New("the store does not keep its password references or proxy command: set the plugin's targets option to the folder of its target file")

// writeStoredTarget writes the store's copy of t as a target file in dir,
// leaving out the settings its own file left out, so that the user's ssh
// configuration fills them as it did.
func writeStoredTarget(dir string, t v1alpha1.Target) error {
	c := t.Spec.Connector
	if c.Password != "" || c.SudoPassword != "" || c.ProxyCommand {
		return fmt.Errorf("target %s: %w", t.Metadata.Name, errNotStored)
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
	spec := map[string]any{"connector": conn}
	if d := t.Spec.Discovery; d != nil {
		disc := map[string]any{}
		if d.Interval != "" {
			disc["interval"] = d.Interval
		}
		if len(d.IncludePaths) > 0 {
			disc["includePaths"] = d.IncludePaths
		}
		if len(d.ExcludePaths) > 0 {
			disc["excludePaths"] = d.ExcludePaths
		}
		if len(d.ContentExcludePaths) > 0 {
			disc["contentExcludePaths"] = d.ContentExcludePaths
		}
		if d.ContentLimit > 0 {
			disc["contentLimit"] = d.ContentLimit
		}
		spec["discovery"] = disc
	}
	meta := map[string]any{"name": t.Metadata.Name}
	if len(t.Metadata.Labels) > 0 {
		meta["labels"] = t.Metadata.Labels
	}
	doc := map[string]any{
		"apiVersion": v1alpha1.APIVersion, "kind": v1alpha1.KindTarget, "metadata": meta, "spec": spec,
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("target %s: %w", t.Metadata.Name, err)
	}
	// JSON is YAML: the loader reads it as any target file. The first line
	// marks a generated file, which may carry the import's labels.
	b = append([]byte(recordMarker+"\n"), b...)
	return os.WriteFile(filepath.Join(dir, t.Metadata.Name+".yaml"), b, 0o600)
}

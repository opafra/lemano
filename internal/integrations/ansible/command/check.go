// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/exitcode"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// EnvCheckResults names the file the callback plugin writes a check-mode
// run's results to, instead of comparing them itself: lemano ansible
// check sets it.
const EnvCheckResults = "LEMANO_ANSIBLE_CHECK_RESULTS"

const (
	pluginMissingHint = "is the lemano.lemano collection installed? (ansible-galaxy collection install lemano.lemano)"
	pluginMissingText = "the lemano.lemano.record callback plugin was not found, and nothing was run: " + pluginMissingHint
)

// CheckRequest is what check-results begin and end read on standard
// input, as the callback plugin sends it.
type CheckRequest struct {
	RecordSource
	// Hosts are the hosts of the run, with their tasks for end.
	Hosts []RecordHost `json:"hosts"`
	// Refresh is set when begin took a fresh pass of the hosts; Read is
	// what begin answered for each, so that end leaves out a host that
	// could not be read.
	Refresh bool               `json:"refresh,omitempty"`
	Read    []RecordHostResult `json:"read,omitempty"`
	// Warnings are the plugin's own notes about the run, such as the
	// tasks that ran for real.
	Warnings []string `json:"warnings,omitempty"`
	// Playbooks are the playbooks of the run, as Ansible names them;
	// Selection says that it ran only some of their tasks (tags, start).
	Playbooks []string `json:"playbooks,omitempty"`
	Selection string   `json:"selection,omitempty"`
	// ContentKey is the key, in hex, begin gave for the run's keyed
	// hashes of inline content. The plugin hands it back on this pipe
	// only; it is kept in memory and never printed.
	ContentKey string `json:"contentKey,omitempty"`
}

// checkBeginResponse is what check-results begin prints: the hosts read,
// the key of the run's keyed hashes of inline content and the files whose
// content a diff shows, for the plugin to keep in memory.
type checkBeginResponse struct {
	*RecordResponse
	ContentKey   string   `json:"contentKey,omitempty"`
	ContentPaths []string `json:"contentPaths,omitempty"`
}

// decodeContentKey returns the key of a request, or nil when it has none
// or it is not valid.
func decodeContentKey(s string) []byte {
	key, err := hex.DecodeString(s)
	if err != nil || len(key) == 0 {
		return nil
	}
	return key
}

// readByHost indexes the hosts begin read, by host.
func readByHost(hs []RecordHostResult) map[string]RecordHostResult {
	if len(hs) == 0 {
		return nil
	}
	m := map[string]RecordHostResult{}
	for _, h := range hs {
		m[h.Host] = h
	}
	return m
}

// explainRules returns the rules of package scripts: Lemano's own, then
// the user's, from lemano/explain/*.yaml in the user's configuration
// folder. User rules that cannot be read are left out, with a warning.
func explainRules() ([]ansible.ExplainRule, string) {
	rules, err := ansible.BuiltinExplainRules()
	if err != nil {
		return nil, "the rules of package scripts could not be read: " + err.Error()
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return rules, ""
	}
	mine, err := ansible.LoadExplainRules(filepath.Join(dir, "lemano", "explain"))
	if err != nil {
		return rules, "your rules of package scripts are left out: " + err.Error()
	}
	return append(rules, mine...), ""
}

// explainFor is what explains a host's objects: the rules of package
// scripts, and what its fresh pass read (the first boot, the files from
// the image).
func explainFor(rules []ansible.ExplainRule, read map[string]RecordHostResult, host string) ansible.Explain {
	ex := ansible.Explain{Rules: rules, Image: true}
	if r, ok := read[host]; ok && r.Recorded {
		ex.TimesRead = true
		ex.FirstBoot = r.FirstBoot
		ex.BirthTimes = r.BirthTimes
		ex.ImageFiles = map[string]bool{}
		for _, p := range r.ImageFiles {
			ex.ImageFiles[p] = true
		}
	}
	return ex
}

// notReadCode is the exit code for hosts that could not be read or
// compared: a host whose pass failed has the code lemano gives that
// failure (a refused host key is 4, a held lock 5), any other 7; the
// highest of them.
func notReadCode(hs []RecordHostResult) int {
	code := ExitOK
	for _, h := range hs {
		c := ExitPartial
		if h.ErrorReason != "" {
			c = exitcode.ForReason(h.ErrorReason)
		}
		code = max(code, c)
	}
	return code
}

// readHosts names the hosts begin read: those the run targets.
func readHosts(hs []RecordHostResult) []string {
	out := make([]string, 0, len(hs))
	for _, h := range hs {
		out = append(out, h.Host)
	}
	return out
}

// CheckReport is the result of a check against a playbook.
type CheckReport struct {
	// Playbooks are the playbooks compared: forgotten means managed by
	// none of them. Selection is set when the run ran only some of their
	// tasks (tags, start): nothing is then listed as forgotten.
	Playbooks []string               `json:"playbooks"`
	Selection string                 `json:"selection,omitempty"`
	Hosts     []ansible.HostCheck    `json:"hosts"`
	Roles     []ansible.RoleCoverage `json:"roles"`
	// NotRead lists the hosts that could not be compared, and why.
	NotRead []RecordHostResult `json:"notRead,omitempty"`
	// Unsafe lists the tasks that run for real in check mode, or could
	// not be inspected, when the check was allowed to run them.
	Unsafe []ansible.ScanFinding `json:"unsafe,omitempty"`
	// Warnings are notes about the run.
	Warnings []string `json:"warnings,omitempty"`
}

// ranTasks reports whether a task other than fact gathering ran on a
// host (was not skipped).
func ranTasks(tasks []ansible.TaskResult) bool {
	for _, t := range tasks {
		short := t.Action[strings.LastIndexByte(t.Action, '.')+1:]
		if !t.Skipped && short != "setup" && short != "gather_facts" {
			return true
		}
	}
	return false
}

// findings reports whether anything is drifted, missing or forgotten.
func (r *CheckReport) findings() bool {
	for _, h := range r.Hosts {
		if h.Counts.Drifted+h.Counts.Missing+h.Counts.Forgotten > 0 {
			return true
		}
	}
	return false
}

func (a *app) checkResultsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:    "check-results",
		Short:  "Compare a check-mode run: called by the lemano.lemano.record callback plugin",
		Hidden: true,
		Args:   exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("check-results needs a subcommand: begin or end")
		},
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "begin",
		Short: "Read the play's hosts before a check-mode run",
		Long: `Read a JSON request on standard input and take a pass on the target of
each host, so that the comparison after the run is made with what the
hosts hold now; print the result as JSON. The lemano.lemano.record
callback plugin runs this in check mode; it is not meant to be run by
hand.`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			var req CheckRequest
			if err := readRequest(a.opts.Stdin, &req); err != nil {
				return err
			}
			names := make([]string, len(req.Hosts))
			for i, h := range req.Hosts {
				names[i] = h.Host
			}
			resp, err := a.recordPass(cmd.Context(), RecordRun{}, req.RecordSource, "", names, nil, false)
			if err != nil {
				return err
			}
			// The key of the keyed hashes of inline content, for this run:
			// on the pipe to the plugin, which keeps it in memory.
			key := make([]byte, 32)
			out := checkBeginResponse{RecordResponse: resp}
			if _, err := rand.Read(key); err == nil {
				out.ContentKey = hex.EncodeToString(key)
			}
			clear(key)
			out.ContentPaths = a.contentPathList(cmd.Context(), names, readByHost(resp.Hosts))
			return printObject(cmd.OutOrStdout(), outputJSON, out)
		},
	})
	var output string
	end := &cobra.Command{
		Use:   "end",
		Short: "Compare the hosts with the results of a check-mode run",
		Long: `Read a JSON request on standard input with the results of each task of a
check-mode run, compare them with the latest generation of each host and
print the comparison. The lemano.lemano.record callback plugin runs this
in check mode; it is not meant to be run by hand.`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			var req CheckRequest
			if err := readRequest(a.opts.Stdin, &req); err != nil {
				return err
			}
			report, err := a.compareRun(cmd.Context(), req, readByHost(req.Read), readHosts(req.Read))
			if err != nil {
				return err
			}
			report.Warnings = append(report.Warnings, req.Warnings...)
			// The content lines are those of lemano ansible check: the
			// same code reads the stored content and compares it.
			key := decodeContentKey(req.ContentKey)
			defer clear(key)
			cwd, _ := os.Getwd()
			hosts, err := a.codifyHosts(cmd.Context(), report, req, false, key)
			if err != nil {
				return err
			}
			ansible.AttachContentDiffs(hosts, absPaths(req.Playbooks, cwd))
			for i := range report.Hosts {
				report.Hosts[i] = hosts[i].Check
			}
			return a.printReport(cmd.OutOrStdout(), output, report, false)
		},
	}
	addOutputFlag(end, &output)
	cmd.AddCommand(end)
	return cmd
}

// failedAt names the last task that failed, the one that stopped the host.
func failedAt(tasks []ansible.TaskResult) string {
	for i := len(tasks) - 1; i >= 0; i-- {
		if tasks[i].Failed {
			return fmt.Sprintf(" at the task %q", tasks[i].Name)
		}
	}
	return ""
}

// compareRun compares each host with its tasks' results. read holds the
// fresh pass of each host, by host, when one was taken; a host with none
// is compared with its target's latest generation. expected are the hosts
// the run targets: one with no result is not compared, and said so.
func (a *app) compareRun(ctx context.Context, req CheckRequest, read map[string]RecordHostResult, expected []string) (*CheckReport, error) {
	hosts := req.Hosts
	seen := map[string]bool{}
	for _, h := range hosts {
		if err := ansible.RejectMasked(h.Host, h.Tasks); err != nil {
			return nil, err
		}
		seen[h.Host] = true
	}
	for _, h := range expected {
		if !seen[h] {
			seen[h] = true
			hosts = append(hosts, RecordHost{Host: h})
		}
	}
	c, err := a.recordClient()
	if err != nil {
		return nil, storeError(err)
	}
	defer func() { _ = c.Close() }()
	list, err := c.GetTargets(ctx, v1alpha1.GetTargetsRequest{})
	if err != nil {
		return nil, storeError(err)
	}
	report := &CheckReport{Playbooks: req.Playbooks, Selection: req.Selection, Hosts: []ansible.HostCheck{}}
	rules, warning := explainRules()
	if warning != "" {
		report.Warnings = append(report.Warnings, warning)
	}
	if report.Playbooks == nil {
		report.Playbooks = []string{}
	}
	byHost := map[string][]ansible.TaskResult{}
	for _, h := range hosts {
		if r, ok := read[h.Host]; ok && !r.Recorded {
			report.NotRead = append(report.NotRead, r)
			continue
		}
		if h.Unreachable {
			report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Host, Reason: "unreachable: Ansible could not reach it", Cause: "unreachable"})
			continue
		}
		if h.Failed {
			// The tasks not reached claim nothing: comparing would call what
			// they manage forgotten.
			report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Host, Reason: "the play failed" + failedAt(h.Tasks) + ": nothing to compare",
				Cause: "play failed", Fix: "fix the failure and check again"})
			continue
		}
		if !ranTasks(h.Tasks) {
			// Comparing would call everything on the host forgotten.
			report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Host, Reason: "no task ran on " + h.Host + ": nothing to compare",
				Cause: "no task", Fix: "add tasks or check with your site playbook"})
			continue
		}
		target := ""
		if r, ok := read[h.Host]; ok {
			target = r.Target
		} else if m, _ := ansible.HostTargets([]string{h.Host}, list.Items); len(m) == 1 {
			target = m[0][1]
		}
		if target == "" {
			report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Host, Reason: "no target", Cause: "no target",
				Fix: "run lemano ansible discover first, or run the check without --no-refresh"})
			continue
		}
		objs, err := c.GetObjects(ctx, v1alpha1.ObjectsRequest{Name: target, IncludeStatus: true})
		if err != nil {
			report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Host, Target: target, Reason: errorText(err), Cause: causeOf(errorText(err)), ErrorReason: apiReason(err)})
			continue
		}
		var diff *v1alpha1.Diff
		if d, err := c.Diff(ctx, v1alpha1.DiffRequest{Name: target, Baseline: true, To: -1}); err == nil {
			diff = d
		}
		byHost[h.Host] = h.Tasks
		ex := explainFor(rules, read, h.Host)
		// The few package source files, from the stored generation: whether
		// one is the distribution's own needs what it names.
		if paths := ansible.SourcePaths(objs); len(paths) > 0 {
			gen := objs.Generation
			if got, err := c.GetContents(ctx, v1alpha1.ContentsRequest{Name: target, Generation: &gen, Paths: paths, Content: v1alpha1.ContentSafe}); err == nil {
				ex.DistroSources = ansible.DistroSources(objs, got.Files)
			}
		}
		report.Hosts = append(report.Hosts, ansible.CompareExplained(h.Host, objs, h.Tasks, diff, req.Selection, ex))
	}
	if req.Selection == "" {
		report.Roles = ansible.RolesCoverage(byHost)
	}
	return report, nil
}

func (a *app) checkCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "check PLAYBOOK... [-i INVENTORY]... [--limit PATTERN] [flags] [ansible-playbook flags]",
		Short: "Compare servers with what a playbook would do, in check mode",
		Example: `  lemano ansible check site.yml -i inventories/prod/hosts.yml
  lemano ansible check site.yml -i hosts.ini --limit 'web:&eu' --detailed-exitcode
  lemano ansible check site.yml -i hosts.ini --no-refresh -o json`,
		Long: `Run ansible-playbook --check --diff on PLAYBOOK with the lemano.lemano.record
callback plugin, and compare what each task would do with what Lemano
read on each host just before. Each object is in sync (a task manages it
and would not change it), drifted (a task would change it), missing (a
task wants it and the host does not have it) or forgotten (on the host,
meaningful, and in no task). Tasks the comparison cannot use are listed
as not tracked, with the reason. Coverage is the share of the host's
meaningful objects that a task manages, and for each role the share of
its tasks that map to objects.

A task with check_mode: false runs for real in check mode, and an
include whose file name is templated cannot be inspected before the run.
Before anything runs, the playbook is loaded with Ansible's own loader:
when it has such tasks, the check names each one and refuses, unless
--allow-unsafe-tasks is given.

Flags:
  -i, --inventory INVENTORY  an inventory, as ansible-playbook takes it (repeatable)
      --limit PATTERN        the hosts to check, as ansible-playbook --limit takes it
      --allow-unsafe-tasks   run the playbook even when tasks run for real in check mode
      --no-refresh           compare with each host's latest generation, without a new pass
      --accept-new-host-key  pin the key of a host that has none pinned and is not in your
                             known_hosts files (without it, such a host is refused)
  -o, --output FORMAT        json or yaml (default: text for people)
      --detailed-exitcode    exit 8 when something is drifted, missing or forgotten
      --all-files            list each file of a forgotten folder, not one entry for it
  -J, --ask-vault-pass      ask once for the vault password, without echo

A folder of at least 10 files, every one owned by no package, that holds
nothing else Lemano read, is shown as one forgotten entry with its file
count and size; --all-files lists its files.

Every other flag goes to ansible-playbook (-e, --vault-password-file,
-u and the like). The lemano.lemano collection must be installed.

Exit codes: 0 the check ran; 8 with --detailed-exitcode, something is
drifted, missing or forgotten; 2 unsafe tasks refused, or a usage error;
7 a host could not be read or compared; 4 a host's key is not pinned
(see --accept-new-host-key) or changed; 3 and 5 a host unreachable or
locked, when no other host failed worse; 1 other errors. The code is the
highest of the hosts'.`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runCheck(cmd, args)
		},
	}
}

// checkArgs is a command line of lemano ansible check.
type checkArgs struct {
	playbooks, inventories, extra []string
	limit, output                 string
	allowUnsafe, noRefresh        bool
	// acceptNewHostKey pins the key of a host that has none pinned and is
	// not in the user's known_hosts files; without it such a host is
	// refused.
	acceptNewHostKey   bool
	detailed, allFiles bool
	// withSecrets reads the content of the files the rules keep hidden,
	// for codify --with-secrets.
	withSecrets bool
	// askVault is --ask-vault-pass: the password is asked for once.
	askVault bool
}

// playbookValueFlags are the flags of ansible-playbook that take their
// value as the next argument.
var playbookValueFlags = map[string]bool{
	"-e": true, "--extra-vars": true, "-u": true, "--user": true, "--vault-id": true,
	"--vault-password-file": true, "--vault-pass-file": true, "-t": true, "--tags": true,
	"--skip-tags": true, "-f": true, "--forks": true, "-c": true, "--connection": true,
	"-T": true, "--timeout": true, "--private-key": true, "--key-file": true, "-M": true,
	"--module-path": true, "--become-user": true, "--become-method": true, "--start-at-task": true,
	"--ssh-common-args": true, "--ssh-extra-args": true, "--scp-extra-args": true, "--sftp-extra-args": true,
}

func splitCheckArgs(args []string) (checkArgs, error) {
	var c checkArgs
	value := func(i *int, name, v string, has bool) (string, error) {
		if has {
			return v, nil
		}
		if *i+1 >= len(args) {
			return "", usagef("%s needs a value", name)
		}
		*i++
		return args[*i], nil
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, v, has := strings.Cut(a, "=")
		var err error
		switch {
		case name == "-i" || name == "--inventory":
			v, err = value(&i, name, v, has)
			c.inventories = append(c.inventories, v)
		case strings.HasPrefix(a, "-i") && !strings.HasPrefix(a, "--"):
			c.inventories = append(c.inventories, a[2:])
		case name == "--limit" || name == "-l":
			c.limit, err = value(&i, name, v, has)
		case strings.HasPrefix(a, "-l") && !strings.HasPrefix(a, "--"):
			// The value attached, as ansible-playbook takes it: -lweb.
			c.limit = a[2:]
		case name == "-o" || name == "--output":
			c.output, err = value(&i, name, v, has)
		case a == "--allow-unsafe-tasks":
			c.allowUnsafe = true
		case a == "--no-refresh":
			c.noRefresh = true
		case a == "--accept-new-host-key":
			c.acceptNewHostKey = true
		case a == "--all-files":
			c.allFiles = true
		case a == "--detailed-exitcode":
			c.detailed = true
		case isAskFlag(a):
			c.askVault = true
		case a == "--check" || a == "-C" || a == "--diff" || a == "-D":
			// Always given.
		case strings.HasPrefix(a, "-"):
			c.extra = append(c.extra, a)
			if playbookValueFlags[a] && i+1 < len(args) {
				i++
				c.extra = append(c.extra, args[i])
			}
		default:
			c.playbooks = append(c.playbooks, a)
		}
		if err != nil {
			return c, err
		}
	}
	if len(c.playbooks) == 0 {
		return c, usagef("check needs a playbook")
	}
	return c, checkOutput(c.output)
}

func (a *app) runCheck(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	for _, h := range args {
		if h == "-h" || h == "--help" {
			return cmd.Help()
		}
	}
	ca, err := splitCheckArgs(args)
	if err != nil {
		return err
	}
	run, err := a.checkPlaybook(ctx, ca)
	if err != nil {
		return err
	}
	report := run.report
	if err := a.printReport(a.opts.Stdout, ca.output, report, ca.allFiles); err != nil {
		return err
	}
	switch {
	case len(report.NotRead) > 0:
		return &exitError{code: notReadCode(report.NotRead)}
	case ca.detailed && report.findings():
		return &exitError{code: ExitChanged}
	}
	return nil
}

// checkRun is a check's run: its report, and what codify needs besides.
type checkRun struct {
	report *CheckReport
	req    CheckRequest
	hosts  []ansible.CodifyHost
	cwd    string
	// plays are the plays with every host they target, whatever the
	// limit.
	plays []ansible.ScanPlay
}

// checkPlaybook runs a check: the safety scan, a fresh pass of the hosts,
// the playbook in check mode, the comparison and the content diffs of
// drifted files.
func (a *app) checkPlaybook(ctx context.Context, ca checkArgs) (*checkRun, error) {
	cwd, _ := os.Getwd()
	if ca.askVault {
		// Asked once here, not by ansible-playbook alone: the scan and
		// the reads need the password too. The script that gives it
		// takes the place of the option on the playbook's command line.
		script, stop, err := a.askVaultScript()
		if err != nil {
			return nil, err
		}
		defer stop()
		ca.extra = append(slices.Clone(ca.extra), "--vault-password-file="+script)
	}
	scan := a.opts.Scan
	if scan == nil {
		scan = ansible.Scan
	}
	sreq := ansible.ScanRequest{Playbooks: ca.playbooks, Inventories: ca.inventories, Limit: ca.limit}
	sreq.ExtraVars, sreq.VaultIDs, sreq.VaultPasswordFiles = scanSettings(ca.extra)
	found, err := scan(ctx, sreq, cwd)
	if err != nil {
		return nil, err
	}
	if found.PluginMissing {
		return nil, errors.New(pluginMissingText)
	}
	for _, f := range found.Findings {
		if f.Why == ansible.UnsafeTemplated && f.Action == ansible.ScanPlayHosts && ca.allowUnsafe {
			_, _ = fmt.Fprintf(a.opts.Stderr, "lemano ansible: warning: play %q: %s\n", f.Name, playHostsText)
		}
	}
	if !ca.noRefresh && len(found.Hosts) == 0 {
		_, _ = fmt.Fprintln(a.opts.Stderr, "lemano ansible: warning: no host of the playbook was found in the inventory: no host is read before the run")
	}
	if len(found.Findings) > 0 && !ca.allowUnsafe {
		for _, f := range found.Findings {
			if f.Action == ansible.ScanPlayHosts {
				_, _ = fmt.Fprintf(a.opts.Stderr, "lemano ansible: play %q: %s\n", f.Name, playHostsText)
				continue
			}
			_, _ = fmt.Fprintf(a.opts.Stderr, "lemano ansible: %s: task %q (%s) %s\n", f.Path, f.Name, f.Action, unsafeText(f.Why))
		}
		return nil, usagef("the playbook has %d task(s) that run for real in check mode or cannot be inspected before the run; "+
			"nothing was run: add --allow-unsafe-tasks to run it all the same", len(found.Findings))
	}

	src := RecordSource{Inventories: ca.inventories, Cwd: cwd, Limit: ca.limit, LockWait: 450, RequireKnownKey: !ca.acceptNewHostKey}
	_, src.VaultIDs, src.VaultPasswordFiles = scanSettings(ca.extra)
	var read map[string]RecordHostResult
	if !ca.noRefresh && len(found.Hosts) > 0 {
		resp, err := a.recordPass(ctx, RecordRun{}, src, "", found.Hosts, nil, false)
		if err != nil {
			return nil, err
		}
		if resp.StoreCreated != nil {
			_, _ = fmt.Fprintf(a.opts.Stderr, "lemano ansible: created your Lemano store (%s) and its key (%s). Back up the key: without it this history cannot be read.\n",
				resp.StoreCreated.Store, resp.StoreCreated.Key)
		}
		read = map[string]RecordHostResult{}
		for _, h := range resp.Hosts {
			read[h.Host] = h
		}
	}

	dir, err := os.MkdirTemp("", "lemano-ansible-check-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	results := filepath.Join(dir, "results.json")
	pargs := []string{"--check", "--diff"}
	for _, i := range ca.inventories {
		pargs = append(pargs, "-i", i)
	}
	if ca.limit != "" {
		pargs = append(pargs, "--limit", ca.limit)
	}
	pargs = append(append(pargs, ca.extra...), ca.playbooks...)
	configured := a.opts.ConfiguredCallbacks
	if configured == nil {
		configured = ansible.ConfiguredCallbacks
	}
	env := []string{EnvCheckResults + "=" + results,
		"ANSIBLE_CALLBACKS_ENABLED=" + callbacksEnabled(os.Getenv("ANSIBLE_CALLBACKS_ENABLED"), configured(ctx, cwd))}
	if p := a.writeContentPaths(ctx, dir, found.Hosts, read); p != "" {
		env = append(env, EnvContentPaths+"="+p)
	}
	// A key for this run alone: never stored, nor logged, nor in the
	// environment itself. Without one the plugin sends no hash.
	contentKey, keyFile, keyErr := newContentKey(dir)
	if keyErr == nil {
		env = append(env, EnvContentKey+"="+keyFile)
	}
	runPlaybook := a.opts.RunPlaybook
	if runPlaybook == nil {
		runPlaybook = a.runPlaybook
	}
	status, err := runPlaybook(ctx, pargs, env)
	if err != nil {
		return nil, err
	}
	var req CheckRequest
	b, err := os.ReadFile(results) //nolint:gosec // the file of this command's own folder
	if err != nil {
		return nil, fmt.Errorf("%s exited with status %d and the lemano.lemano.record callback plugin left no results: %s", ansible.PlaybookCommand, status, pluginMissingHint)
	}
	err = json.Unmarshal(b, &req)
	clear(b)
	if err != nil {
		return nil, fmt.Errorf("read the results of the run: %w", err)
	}
	if len(req.Playbooks) == 0 {
		req.Playbooks = ca.playbooks
	}
	report, err := a.compareRun(ctx, req, read, found.Hosts)
	if err != nil {
		return nil, err
	}
	report.Warnings = append(report.Warnings, req.Warnings...)
	if ca.allowUnsafe {
		report.Unsafe = found.Findings
	}
	run := &checkRun{report: report, req: req, cwd: cwd, plays: found.Plays}
	if run.hosts, err = a.codifyHosts(ctx, report, req, ca.withSecrets, contentKey); err != nil {
		return nil, err
	}
	ansible.AttachContentDiffs(run.hosts, absPaths(ca.playbooks, cwd))
	for i := range report.Hosts {
		report.Hosts[i] = run.hosts[i].Check
	}
	return run, nil
}

// callbacksEnabled returns the callbacks the run enables: the effective
// list Ansible reports (from the environment, else ansible.cfg), else the
// environment's when it could not be read, and the plugin. The variable
// set for the run replaces ansible.cfg's setting, so the user's own
// callbacks are kept in it.
func callbacksEnabled(env string, effective []string) string {
	const plugin = "lemano.lemano.record"
	list := effective
	if list == nil && strings.TrimSpace(env) != "" {
		list = strings.Split(env, ",")
	}
	var out []string
	for _, c := range list {
		if c = strings.TrimSpace(c); c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if !slices.Contains(out, plugin) {
		out = append(out, plugin)
	}
	return strings.Join(out, ",")
}

// playHostsText says why a play's hosts are not read before the run.
const playHostsText = "its hosts are templated with variables known only during the run: they are not read before it"

// scanSettings returns, from the flags passed on to ansible-playbook,
// the extra variables and vault settings the scan needs to load the
// playbook as the run will.
func scanSettings(extra []string) (vars, vaultIDs, vaultFiles []string) {
	for i := 0; i < len(extra); i++ {
		a := extra[i]
		name, v, has := strings.Cut(a, "=")
		if !strings.HasPrefix(a, "--") && len(a) > 2 && strings.HasPrefix(a, "-e") {
			name, v, has = "-e", a[2:], true
		}
		var list *[]string
		switch name {
		case "-e", "--extra-vars":
			list = &vars
		case "--vault-id":
			list = &vaultIDs
		case "--vault-password-file", "--vault-pass-file":
			list = &vaultFiles
		default:
			continue
		}
		if !has {
			rest := extra[i+1:]
			if len(rest) == 0 {
				continue
			}
			v = rest[0]
			i++
		}
		*list = append(*list, v)
	}
	return vars, vaultIDs, vaultFiles
}

func unsafeText(why string) string {
	switch why {
	case ansible.UnsafeCheckMode:
		return "sets check_mode: false: it runs for real in check mode"
	case ansible.UnsafeTemplated:
		return "includes a file whose name is templated: what it runs cannot be inspected before the run"
	}
	return "includes a file that could not be read before the run"
}

// runPlaybook runs ansible-playbook with args, its output on this
// program's standard error so that standard output carries the report
// alone, and returns its exit status.
func (a *app) runPlaybook(ctx context.Context, args, env []string) (int, error) {
	path, err := exec.LookPath(ansible.PlaybookCommand)
	if err != nil {
		return 0, fmt.Errorf("%s was not found on PATH: install ansible-core", ansible.PlaybookCommand)
	}
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // ansible-playbook with the operator's own arguments
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, a.opts.Stderr, a.opts.Stderr
	cmd.Env = append(os.Environ(), env...)
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return 0, err
}

// printReport prints a check's report as text, JSON or YAML.
func (a *app) printReport(w io.Writer, format string, r *CheckReport, allFiles bool) error {
	if !allFiles {
		// Each forgotten folder stands for its files.
		c := *r
		c.Hosts = ansible.CollapseFolders(r.Hosts)
		r = &c
	}
	if format != outputTable {
		return printObject(w, format, r)
	}
	_, err := io.WriteString(w, ansible.CheckText(r.Playbooks, r.Selection, r.Hosts, r.Roles, notReadText(r.NotRead), r.Unsafe, r.Warnings))
	return err
}

func notReadText(hs []RecordHostResult) []string {
	var out []string
	for _, h := range hs {
		s := h.Host + ": not compared: " + h.Reason
		if h.Fix != "" {
			s += "; " + h.Fix
		}
		out = append(out, s)
	}
	return out
}

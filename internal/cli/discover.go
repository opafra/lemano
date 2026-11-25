// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) discoverCommand() *cobra.Command {
	var (
		req      v1alpha1.DiscoverRequest
		output   string
		detailed bool
	)
	cmd := &cobra.Command{
		Use:   "discover [NAME...] [-l SELECTOR] [-f PATH]",
		Short: "Run a discovery pass on targets",
		Long: `Run a discovery pass on targets: connect over SSH, read the host's facts,
and record the pass. A new generation is written when a counted fact changed
since the latest one, or for a target's first pass; every pass is logged.

Targets are read from the target files in PATH (a file or a directory, read
recursively; default the current directory). Name targets, select them by
label with -l, or give neither to read every target found.

Settings a target file leaves out (the host name behind an alias, port,
user, identity files, jump hosts, proxy command) are read from your ssh
configuration through ssh -G; settings the file states always win. Every
jump host's key is pinned like a target's. Turn this off for one target
with spec.connector.sshConfig: false, or for the run with --ssh-config none.

An unknown host key is refused unless --accept-new-host-key is given; a
changed host key is always refused, whatever the ssh configuration says.

A pass runs as root through sudo -n; when sudo is refused it runs as the
login user, and what it cannot read makes it partial (exit code 7). A
target declared with spec.connector.privilege: user is read as the login
user without trying sudo: what it cannot read for lack of privilege is
listed as skipped (needs root), and does not make the pass partial.

Every reason a pass did not read something is named: unsafeFolder (the file
is in a folder that users other than the reader can change), permissionDenied,
notRegular (a link or a special file), vanished (listed, then gone when
read), hostKernel (a kernel parameter of the host), unreadable,
contentChanged, passTimeLimit (the pass ran out of spec.timeouts.pass
before reading it), and the failures of a step, the stream or the
connection.
Each makes the pass partial (exit code 7), except vanished and hostKernel,
which are only listed. For a reason about one path,
spec.discovery.acceptNotRead in the target file accepts the paths you name:
the pass is then complete, and the files stay listed with their reason in
this command's output, in get, history and summary. When a pass is partial
only for such reasons, the command prints the lines to add.

With --detailed-exitcode, the exit code also says whether anything was
recorded: 0 when no generation was written (nothing changed), 8 when at
least one was written and nothing failed. A failure (exit codes 1 to 7 and
130) always takes precedence over 8, so a change never hides a failure.
Without the flag a pass that writes a generation exits 0.

Lemano has no daemon: a pass runs when something starts it (a systemd
timer, cron, or the Ansible callback after a playbook). To discover on a
schedule, run this command from a systemd timer or cron at the target's
interval.`,
		Example: `  lemano discover web-07
  lemano discover -l role=web,env=prod -f targets/
  lemano discover -f web-07.yaml --accept-new-host-key
  lemano discover -f targets/ --detailed-exitcode`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			if len(args) > 0 && req.Selector != "" {
				return usagef("give target names or a selector (-l), not both")
			}
			if req.Parallel < 1 {
				return usagef("--parallel must be at least 1, got %d", req.Parallel)
			}
			req.Names = args
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.Discover(cmd.Context(), req)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if output != outputTable {
				if err := printObject(out, output, resp); err != nil {
					return err
				}
			} else if err := printDiscover(cmd, resp); err != nil {
				return err
			}
			return discoverFailures(cmd, resp, detailed, output == outputJSON)
		},
	}
	f := cmd.Flags()
	f.StringVarP(&req.Filename, "filename", "f", "", "target file or directory of target files (default the current directory)")
	f.StringVarP(&req.Selector, "selector", "l", "", "label selector: key=value pairs separated by commas, all of which must match")
	f.BoolVar(&req.AcceptNewHostKey, "accept-new-host-key", false, "pin the host key of a target that has none pinned (a changed key is always refused)")
	f.BoolVar(&req.FullPackageCheck, "full-package-check", false, "run the package manager's full check of every package file now, even if it is not due")
	f.BoolVar(&detailed, "detailed-exitcode", false, "exit 8 when a generation was written and nothing failed (a failure still exits with its own code)")
	f.IntVar(&req.Parallel, "parallel", v1alpha1.DefaultParallel, "how many targets to read at once")
	addOutputFlag(cmd, &output)
	return cmd
}

func printDiscover(cmd *cobra.Command, resp *v1alpha1.DiscoverResponse) error {
	out := cmd.OutOrStdout()
	st := styleOf(out)
	t := newTable(out, "TARGET", "RESULT", "GENERATION", "PRIVILEGE", "NOTE")
	for _, r := range resp.Results {
		result := string(r.Result)
		if result == "" {
			result = "not run"
		}
		switch {
		case r.Error != nil || r.Result == v1alpha1.PassUnreachable:
			result = st.Red(result)
		case r.Result == v1alpha1.PassChanged || r.Result == v1alpha1.PassPartial:
			result = st.Yellow(result)
		case r.Result == v1alpha1.PassUnchanged:
			result = st.Dim(result)
		}
		t.row(r.Target, result, seqOrDash(r.Generation), orDash(r.Privilege), discoverNote(r))
	}
	if err := t.flush(); err != nil {
		return err
	}
	printSSHConfigNotes(cmd.ErrOrStderr(), resp.Results)
	// What was skipped because it needs root is information, not a
	// failure: it goes with the results, never to standard error.
	for _, r := range resp.Results {
		for _, e := range r.Errors {
			switch {
			case e.Expected:
				_, _ = fmt.Fprintf(out, "skipped (needs root): %s: %s: %s\n", r.Target, errorSubject(e), escapeControl(e.Message))
			case e.Accepted && e.Reason != reasonCredentials:
				_, _ = fmt.Fprintf(out, "not read, accepted (%s): %s: %s: %s\n", e.Reason, r.Target, errorSubject(e), escapeControl(e.Message))
			}
		}
		printCredentialsCount(out, r.Target+": ", r.Errors)
	}
	return nil
}

// errorSubject names what a pass error is about: its kind and scope.
func errorSubject(e v1alpha1.PassError) string {
	if e.Scope == "" {
		return e.Kind
	}
	return escapeControl(e.Kind + " " + e.Scope)
}

// countErrors counts a pass's expected privilege gaps and its other
// errors, leaving out the accepted gaps (see acceptedNote).
func countErrors(errs []v1alpha1.PassError) (expected, other int) {
	for _, e := range errs {
		switch {
		case e.Expected:
			expected++
		case !e.Accepted:
			other++
		}
	}
	return expected, other
}

// acceptedNote says how many things a pass did not read and did not count
// as a gap, with their reasons, or "" for none.
func acceptedNote(errs []v1alpha1.PassError) string {
	var reasons []string
	counts := map[string]int{}
	for _, e := range errs {
		if !e.Accepted {
			continue
		}
		if counts[e.Reason] == 0 {
			reasons = append(reasons, e.Reason)
		}
		counts[e.Reason]++
	}
	parts := make([]string, len(reasons))
	for i, r := range reasons {
		parts[i] = fmt.Sprintf("%d %s", counts[r], r)
	}
	if len(parts) == 0 {
		return ""
	}
	return "not read, accepted: " + strings.Join(parts, ", ")
}

// skippedNote says how many things a pass skipped because they need
// root, or "" for none.
func skippedNote(errs []v1alpha1.PassError) string {
	if n, _ := countErrors(errs); n > 0 {
		return fmt.Sprintf("%d skipped (needs root)", n)
	}
	return ""
}

// discoverNote says in a few words what a pass found.
func discoverNote(r v1alpha1.DiscoverResult) string {
	var notes []string
	switch {
	case r.Error != nil:
		notes = append(notes, string(r.Error.Reason))
	case r.Generation != nil && *r.Generation == 0:
		notes = append(notes, "first discovery")
	case len(r.Changed) > 0:
		notes = append(notes, "changed: "+strings.Join(r.Changed, ", "))
	}
	if o := r.Objects; o != nil && r.Error == nil {
		if n := len(o.Added) + len(o.Removed) + len(o.Changed); n > 0 {
			notes = append(notes, fmt.Sprintf("objects: %d added, %d removed, %d changed", len(o.Added), len(o.Removed), len(o.Changed)))
		}
	}
	if o := r.Objects; o != nil && r.Error == nil {
		for _, u := range o.KindUpdated {
			notes = append(notes, fmt.Sprintf("%s kind updated %s -> %s", u.Kind, u.From, u.To))
		}
	}
	for _, k := range r.Kinds {
		notes = append(notes, fmt.Sprintf("%s: %s -> %s", k.Kind, v1alpha1.KindStateText(k.From), v1alpha1.KindStateText(k.To)))
	}
	if c := r.Coverage; c != nil && len(c.KindsUnsupported) > 0 && r.Error == nil {
		notes = append(notes, "not supported: "+strings.Join(c.KindsUnsupported, ","))
	}
	if r.Rebooted {
		notes = append(notes, "rebooted")
	}
	if r.HostKey != nil && r.HostKey.NewlyPinned {
		notes = append(notes, "pinned "+r.HostKey.Fingerprint)
	}
	if _, other := countErrors(r.Errors); r.Result == v1alpha1.PassPartial && r.Error == nil {
		notes = append(notes, fmt.Sprintf("%d read error(s)", other))
	}
	if n := skippedNote(r.Errors); n != "" {
		notes = append(notes, n)
	}
	if n := acceptedNote(r.Errors); n != "" {
		notes = append(notes, n)
	}
	if len(notes) == 0 {
		return "-"
	}
	return strings.Join(notes, "; ")
}

// discoverFailures reports the targets that failed or were read only in
// part on standard error, and returns the highest exit code among them.
// With detailed, a run that failed nowhere exits ExitChanged when it wrote
// a generation: a failure always takes precedence.
//
// With json (-o json), the document on standard output holds each
// target's error and gaps, and standard error holds the one error object
// instead of the lines.
func discoverFailures(cmd *cobra.Command, resp *v1alpha1.DiscoverResponse, detailed, json bool) error {
	code := ExitOK
	written := false
	var failed, partial []v1alpha1.DiscoverResult
	for _, r := range resp.Results {
		written = written || r.Generation != nil
		if !json {
			printUsersHint(cmd.ErrOrStderr(), r)
		}
		if r.Result == v1alpha1.PassPartial && r.Error == nil {
			partial = append(partial, r)
			if !json {
				for _, e := range r.Errors {
					if r.TimeLimit != nil && e.Reason == v1alpha1.ReasonPassTimeLimit {
						continue
					}
					if !e.Expected && !e.Accepted {
						_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "partial: %s: %s %s: %s (%s)\n", r.Target, escapeControl(e.Kind), escapeControl(e.Scope), escapeControl(e.Message), e.Reason)
					}
				}
				if r.TimeLimit != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "partial: %s: %s\n", r.Target, timeLimitText(*r.TimeLimit))
				}
				printAcceptHint(cmd.ErrOrStderr(), r)
			}
			code = max(code, ExitPartial)
		}
		if r.Error == nil {
			continue
		}
		failed = append(failed, r)
		if !json {
			printError(cmd.ErrOrStderr(), r.Target+": ", r.Error)
		}
		code = max(code, codeFor(r.Error.Reason))
	}
	if code == ExitOK && detailed && written {
		code = ExitChanged
	}
	if code == ExitOK {
		return nil
	}
	if json && code != ExitChanged {
		return discoverJSONFailure(code, failed, partial)
	}
	return &exitError{code: code}
}

// discoverJSONFailure is the failure of a discover with -o json: the
// error of the target that failed, or a count when several did.
func discoverJSONFailure(code int, failed, partial []v1alpha1.DiscoverResult) error {
	switch {
	case len(failed) == 1 && len(partial) == 0:
		e := failed[0].Error
		return &exitError{code: code, msg: failed[0].Target + ": " + e.Message, reason: e.Reason, target: failed[0].Target, hint: hint(withTarget(e, failed[0].Target))}
	case len(failed) > 0:
		return &exitError{code: code, msg: fmt.Sprintf("%d of the targets failed and %d were read only in part: see the error of each in the results", len(failed), len(partial)),
			reason: reasonForCode(code)}
	}
	return &exitError{code: code, msg: fmt.Sprintf("%d target(s) were read only in part: see the errors of each in the results", len(partial)),
		reason: v1alpha1.ReasonPartial}
}

// withTarget returns e naming target, for its hint.
func withTarget(e *v1alpha1.Error, target string) *v1alpha1.Error {
	c := *e
	if c.Target == "" {
		c.Target = target
	}
	return &c
}

// timeLimitText says what a pass the time limit stopped read, what it
// left, and the setting that gives it more time.
func timeLimitText(t v1alpha1.PassTimeLimit) string {
	var b strings.Builder
	fmt.Fprintf(&b, "the pass time limit (%s) ran out; what was read is kept: %d of %d kinds",
		t.Limit, t.KindsRead, t.KindsRead+len(t.KindsNotRead))
	if t.FilesRead+t.FilesNotRead > 0 {
		fmt.Fprintf(&b, ", the content of %d of %d files", t.FilesRead, t.FilesRead+t.FilesNotRead)
	}
	if len(t.KindsNotRead) > 0 {
		fmt.Fprintf(&b, "; not read: %s", strings.Join(t.KindsNotRead, ", "))
	}
	switch {
	case t.CPUs != nil && t.CPULimit != nil && *t.CPULimit < *t.CPUs:
		fmt.Fprintf(&b, "; the host allows %d of its %d processors", *t.CPULimit, *t.CPUs)
	case t.CPUs != nil:
		fmt.Fprintf(&b, "; the host has %d processors", *t.CPUs)
	case t.CPULimit != nil:
		fmt.Fprintf(&b, "; the host allows %d processors", *t.CPULimit)
	}
	if len(t.LoadAverage) == 3 {
		fmt.Fprintf(&b, ", load average %.2f, %.2f, %.2f", t.LoadAverage[0], t.LoadAverage[1], t.LoadAverage[2])
	}
	fmt.Fprintf(&b, ". The next pass reads the rest; to read it all in one pass, raise %s in the target file", t.Setting)
	return b.String()
}

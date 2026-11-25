// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/encode"
)

// The questions a revert asks, and the only answer that approves.
const (
	revertQuestion = "Do you want to revert these changes? Only 'yes' will be accepted."
	keepQuestion   = "Keep these changes? Only 'yes' will be accepted."
	approveAnswer  = "yes"
)

func (a *app) revertCommand() *cobra.Command {
	var (
		req         v1alpha1.RevertRequest
		output      string
		to          int64
		autoApprove bool
		expectPlan  string
		autoConfirm bool
		trial       string
		noTrial     bool
		noContent   bool
		showSecrets bool
		approveCmd  string
	)
	cmd := &cobra.Command{
		Use:   "revert NAME --to SEQ [PATH...] [--sysctl KEY]...",
		Short: "Put a target's files and kernel parameters back to how a generation recorded them",
		Long: `Put the files and kernel parameters (sysctl) of a target back to how
generation SEQ recorded them. This is the only command that writes on a
server; discover, diff and the others only read.

With paths or --sysctl keys, only those are reverted and nothing else is
considered (they are a filter, and so for --delete-added: it deletes only
the added files among the paths you named); with neither, every file and
kernel parameter that differs between generation SEQ and the live host.
Other kinds (packages, users, groups, services, firewall rules, mounts, ...)
are not reverted by this command: the preview lists those that differ, and
a name that is not a file or a kernel parameter is refused with that said.

The revert takes the target's lock and runs a fresh pass, recorded as
discover records it: the preview is the difference between that live state
and generation SEQ, in the direction of the revert ("-" what the host has
now, "+" what it will have). It shows each file's content diff with the
rules of lemano diff (a file that only some users can read, one that
holds sealed text or one that looks like it holds secrets, only with
--show-secrets), its owner, group and mode,
and for a kernel parameter its live value and the value set at boot as two
lines: the live value is set with sysctl -w, the value at boot by reverting
the files that set it.

  - a file that generation SEQ had and the host no longer has is created
    again, with its owner, group and mode;
  - a file the host has and generation SEQ did not is listed, and deleted
    only with --delete-added;
  - a file whose content generation SEQ did not store (larger than the
    content limit, excluded, not read) is listed with the reason; the
    others are reverted if you approve.

Then it asks: "` + revertQuestion + `"
Any other answer cancels (exit code 1). --dry-run shows the preview and
stops. Every plan carries a digest, printed on the "Plan digest" line and
as planDigest in -o json and -o yaml: a keyed hash of what this revert
would do on the host (the target, the generation, the options that change
the writes, and for each change its path or key, its action, and the keyed
hashes, mode and owner of the file before and after), which says nothing
about the content of a file and does not move when something else changes
on the host.

Without a terminal to ask on, or with -o json or -o yaml, and without
--expect-plan or --auto-approve, the command shows the same preview as
--dry-run, writes nothing on the server and records no revert, and fails
with exit code 9 (ConfirmationRequired); its error holds the command that
approves the plan shown: yours plus --expect-plan DIGEST.

--expect-plan DIGEST is the approval of a plan you were shown: no question
is asked. The command reads the server again and builds its plan; when that
plan has the digest, it is applied, and the check before each write still
refuses a file that changed during the run. When it has another digest
(something the revert touches changed since), nothing is written, the new
plan is shown and the command fails with exit code 9, with the command that
approves the new plan. --auto-approve accepts whatever plan the run builds,
whether or not it is the one you were shown; it cannot be combined with
--expect-plan.

Each file is written to a temporary file beside it, with its final mode
from the start, checked (sshd -t for sshd's configuration, visudo -c for
sudoers), then renamed over the live one. Just before the rename the host
checks that the live file still has the content the preview showed; a file
changed since then is refused, reported as "changed since the preview", and
the others are written. No backup is left on the host: the version being
replaced is in the store, from the fresh pass.

Nothing is restarted. The preview names the services that probably read a
file; --reload NAME (repeatable) reloads one after a successful write,
named as you know it: --reload sshd reloads ssh.service on the Debian
family.

A revert that writes a file controlling access to the host (sshd's
configuration, sudoers, /etc/pam.d, /etc/security, firewall rules,
authorized_keys, /etc/passwd, /etc/shadow, /etc/group, /etc/gshadow,
/etc/nsswitch.conf, /etc/hosts.allow, /etc/hosts.deny) runs as a trial, as
does any revert with --trial: before writing, the host keeps a copy of
each file and a timer that puts them back when the window ends (5m by
default, 1m to 60m). After the write Lemano logs in again over a new
connection (tried again for up to 20s while sshd reloads); if that works
it asks "` + keepQuestion + `"
(--auto-confirm answers yes once the login worked), and on yes the host
drops the timer and the copies. On any other answer, or when the fresh
login fails, the change is undone at once, through the fresh connection or
the one that wrote; the host's timer is the fallback. The timer does not
survive a reboot, so with systemd the host also has a unit that undoes the
trial at boot, before SSH starts; without systemd the undo is an at job,
which runs once atd starts after the boot. When nothing undid it (no atd,
or the boot undo failed) the next discover reports the condition
UnfinishedTrial, to be finished with lemano target end-trial.
--no-trial writes without a trial.

The revert is recorded as a new generation, "reverted to SEQ" in lemano
history, with how it was approved (typed yes, or --auto-approve; for a
trial, typed yes or --auto-confirm) and the result of each change
(applied, skipped or failed, with the reason); a pass then records the
state it left. History moves forward: no generation is removed.

Writing needs root through sudo -n. On a target with privilege: user, only
files the login owns are reverted, and kernel parameters are not; the rest
is listed with the reason.

Exit codes: 0 when every change was applied (or with --dry-run, or when
nothing differs); 1 when the revert is cancelled or a trial is not kept; 3
when the fresh login of a trial failed (the change is undone); 7 when a
change was not applied (a file changed since the preview, a failed
check); 9 when there is nobody to approve it, or the plan is not the one
given to --expect-plan (see above). The questions are asked only on the
text output, at a terminal.`,
		Example: `  lemano revert web-07 --to 12 --dry-run
  lemano revert web-07 --to 12 /etc/nginx/nginx.conf
  lemano revert web-07 --to 12 --sysctl net.ipv4.ip_forward
  lemano revert web-07 --to 12 /etc/ssh/sshd_config --reload sshd
  lemano revert web-07 --to 12 --expect-plan hmac-sha256:3f0c...e9a1 --no-trial
  lemano revert web-07 --to 12 --delete-added --auto-approve --no-trial`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return usagef("want the target's name, then the paths to revert, if any")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			if !cmd.Flags().Changed("to") {
				return usagef("--to SEQ is required: the generation to go back to")
			}
			if to < 0 {
				return usagef("--to %d is not a generation number (0, 1, 2, ...)", to)
			}
			content, err := contentMode(noContent, showSecrets)
			if err != nil {
				return err
			}
			switch {
			case cmd.Flags().Changed("expect-plan") && autoApprove:
				return usagef("--expect-plan approves the plan you were shown and --auto-approve accepts any plan: give one of them")
			case cmd.Flags().Changed("expect-plan") && !v1alpha1.ValidPlanDigest(expectPlan):
				return usagef("--expect-plan %q is not a plan digest: copy the one a preview printed (hmac-sha256: and 64 hexadecimal digits)", expectPlan)
			}
			req.Name, req.Paths, req.To, req.Content, req.ExpectPlan = args[0], args[1:], to, content, expectPlan
			switch {
			case noTrial && cmd.Flags().Changed("trial"):
				return usagef("--trial and --no-trial cannot be combined")
			case noTrial:
				req.Trial = v1alpha1.TrialOff
			case cmd.Flags().Changed("trial"):
				req.Trial, req.TrialWindow = v1alpha1.TrialOn, trial
			}
			tty := a.opts.StdinIsTerminal()
			// Nobody to ask: the same preview as --dry-run, then a failure
			// that says how to approve it.
			confirm := !req.DryRun && !autoApprove && expectPlan == "" && (output != outputTable || !tty)
			if confirm {
				req.DryRun = true
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			ui := &revertUI{
				out: cmd.OutOrStdout(), in: bufio.NewReader(a.opts.Stdin), text: output == outputTable,
				autoApprove: autoApprove, expectPlan: expectPlan != "", autoConfirm: autoConfirm, tty: tty,
			}
			resp, err := c.Revert(cmd.Context(), req, ui)
			if resp != nil {
				if output != outputTable {
					if perr := printObject(cmd.OutOrStdout(), output, resp); perr != nil && err == nil {
						err = perr
					}
				} else {
					ui.finish(resp, req.DryRun)
				}
			}
			var apiErr *v1alpha1.Error
			if errors.As(err, &apiErr) && apiErr.Reason == v1alpha1.ReasonConfirmationRequired && resp != nil && resp.Plan != nil {
				// The plan is not the one that was approved.
				return planChanged(apiErr, resp.Plan, approveCommand(a.args, approveCmd, resp.Plan.PlanDigest))
			}
			if err != nil {
				return err
			}
			if confirm && resp != nil && resp.Plan != nil && resp.Plan.Pending() > 0 {
				return confirmationRequired(resp.Plan, approveCommand(a.args, approveCmd, resp.Plan.PlanDigest))
			}
			return revertOutcome(resp)
		},
	}
	f := cmd.Flags()
	f.Int64Var(&to, "to", 0, "the generation to go back to (required)")
	f.StringVarP(&req.Filename, "filename", "f", "", "target file or directory of target files (default the current directory)")
	f.StringArrayVar(&req.SysctlKeys, "sysctl", nil, "a kernel parameter to revert, live and at boot (repeatable)")
	f.BoolVar(&req.DeleteAdded, "delete-added", false, "delete the files that the generation did not have (only among the named paths, if any)")
	f.BoolVar(&req.DryRun, "dry-run", false, "show the preview and write nothing")
	f.BoolVar(&autoApprove, "auto-approve", false, "write without asking, whatever plan the run builds")
	f.StringVar(&expectPlan, "expect-plan", "", "approve the plan with this digest, as a preview printed it: write only if the plan is unchanged")
	f.StringVar(&trial, "trial", "", "write as a trial that the host undoes after DURATION unless confirmed (default 5m, from 1m to 60m)")
	f.Lookup("trial").NoOptDefVal = v1alpha1.DefaultTrialWindow.String()
	f.BoolVar(&noTrial, "no-trial", false, "write without a trial, even a file that controls access")
	f.BoolVar(&autoConfirm, "auto-confirm", false, "keep a trial's changes once the fresh login worked, without asking")
	f.StringArrayVar(&req.Reloads, "reload", nil, "a service to reload after a successful write, such as sshd (repeatable)")
	f.BoolVar(&noContent, "no-content", false, "do not show what changes in files, only that their content changes")
	f.BoolVar(&showSecrets, "show-secrets", false, "also show the content of files that only some users can read or that look like they hold secrets")
	// A program that runs revert for the user (lemano ansible revert) says
	// what command approves, for it is not this one.
	f.StringVar(&approveCmd, "approve-command", "", "")
	_ = f.MarkHidden("approve-command")
	addOutputFlag(cmd, &output)
	return cmd
}

// confirmationRequired is the failure of a revert that has a plan to
// apply and nobody to approve it.
func confirmationRequired(p *v1alpha1.RevertPlan, command string) error {
	h := "run this command to approve the changes shown above; it reads the server again and applies this plan only if it is unchanged: " + command
	return &hintedError{
		err: &v1alpha1.Error{
			Reason:  v1alpha1.ReasonConfirmationRequired,
			Message: fmt.Sprintf("the revert of %s to generation %d needs approval and there is no one to ask: nothing was written", p.Target, p.To),
			Target:  p.Target,
		},
		hint: h + trialAdvice(p),
	}
}

// planChanged is the failure of a revert given the digest of a plan that
// is not the one it built: the plan shown is the new one.
func planChanged(err *v1alpha1.Error, p *v1alpha1.RevertPlan, command string) error {
	h := "the changes shown above are the plan as it is now; to approve it, run this command, which reads the server again and applies this plan only if it is unchanged: " + command
	return &hintedError{err: err, hint: h + trialAdvice(p)}
}

func trialAdvice(p *v1alpha1.RevertPlan) string {
	if p.Trial == nil {
		return ""
	}
	return " (the revert runs as a trial: add --auto-confirm to keep the changes once the fresh login worked, or --no-trial)"
}

// approveCommand is the command line that approves the plan with digest:
// the user's arguments, without the digest they gave, plus --expect-plan,
// or the command a wrapping program gave, which has no approval flag.
func approveCommand(args []string, given, digest string) string {
	base := given
	if base == "" {
		words := []string{"lemano"}
		for _, a := range encode.DropValueFlag(args, "--expect-plan") {
			words = append(words, encode.ShellQuote(a))
		}
		base = strings.Join(words, " ")
	}
	return base + " --expect-plan " + digest
}

// revertUI shows a revert's plan and asks its questions on the text
// output.
type revertUI struct {
	out         io.Writer
	in          *bufio.Reader
	text        bool
	autoApprove bool
	// expectPlan is set when the command was given a plan digest: the
	// engine asks only when the plan has it.
	expectPlan  bool
	autoConfirm bool
	tty         bool
	// shown is set once the plan was printed.
	shown bool
}

// errNoAnswer means a question could not be asked.
var errNoAnswer = &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid, Message: "no terminal to ask on"}

func (u *revertUI) ApproveRevert(_ context.Context, plan *v1alpha1.RevertPlan) (string, error) {
	if u.text {
		printRevertPlan(u.out, plan)
		u.shown = true
	}
	if plan.Trial != nil && !u.autoConfirm && !u.tty {
		// The engine passes the API error through: a usage error, before
		// anything is written.
		return "", &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid,
			Message: "the revert runs as a trial, which asks to keep the changes after a fresh login, and there is no terminal to ask on; rerun with --auto-confirm, or with --no-trial"}
	}
	if u.expectPlan {
		return v1alpha1.ApprovalExpectPlan, nil
	}
	if u.autoApprove {
		return v1alpha1.ApprovalAutoApprove, nil
	}
	return u.ask(revertQuestion)
}

func (u *revertUI) KeepTrial(_ context.Context, ts *v1alpha1.TrialStatus) (string, error) {
	if u.text {
		_, _ = fmt.Fprintf(u.out, "\nThe fresh login worked. Unless you keep them, they are undone now (and by the host at %s at the latest).\n", timestamp(ts.ExpiresAt))
	}
	if u.autoConfirm {
		return v1alpha1.ApprovalAutoConfirm, nil
	}
	return u.ask(keepQuestion)
}

// ask asks a question and returns ApprovalTyped when the answer is
// yes, "" otherwise.
func (u *revertUI) ask(question string) (string, error) {
	if !u.tty {
		return "", errNoAnswer
	}
	_, _ = fmt.Fprintf(u.out, "\n%s\n  Enter a value: ", styleOf(u.out).Bold(question))
	line, err := u.in.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	_, _ = fmt.Fprintln(u.out)
	if strings.TrimSpace(line) != approveAnswer {
		return "", nil
	}
	return v1alpha1.ApprovalTyped, nil
}

// finish prints what the revert did, or the plan when no question was
// asked (a dry run, or nothing to revert).
func (u *revertUI) finish(resp *v1alpha1.RevertResponse, dryRun bool) {
	if resp.Plan == nil {
		return
	}
	if !u.shown {
		printRevertPlan(u.out, resp.Plan)
	}
	switch {
	case resp.Plan.Pending() == 0:
		_, _ = fmt.Fprintf(u.out, "\nNothing to revert: the live state matches generation %d for what this version reverts.\n", resp.Plan.To)
		return
	case dryRun:
		_, _ = fmt.Fprintln(u.out, "\nDry run: nothing was written.")
		return
	case resp.Cancelled:
		return
	}
	if !resp.Written {
		return
	}
	st := styleOf(u.out)
	_, _ = fmt.Fprintln(u.out, "\n"+st.Bold("Results:"))
	for _, c := range resp.Plan.Changes {
		if c.Result == "" {
			continue
		}
		result := c.Result
		switch result {
		case v1alpha1.ResultApplied:
			result = st.Green(result)
		case v1alpha1.ResultFailed:
			result = st.Red(result)
		case v1alpha1.ResultSkipped:
			result = st.Yellow(result)
		}
		line := fmt.Sprintf("  %s%s %s", result, strings.Repeat(" ", max(0, 8-len(c.Result))), changeName(c))
		switch {
		case c.Skip != "":
			line += ": " + v1alpha1.SkipText(c.Skip)
		case c.Reason != "":
			line += ": " + escapeControl(c.Reason)
		}
		_, _ = fmt.Fprintln(u.out, line)
	}
	if resp.Generation != nil {
		_, _ = fmt.Fprintf(u.out, "\nRecorded as generation %d (%s): reverted to %d.\n", *resp.Generation, resp.Status, resp.Plan.To)
	}
	if resp.Approval != "" {
		_, _ = fmt.Fprintf(u.out, "Approved: %s.\n", v1alpha1.ApprovalText(resp.Approval))
	}
	if t := resp.Trial; t != nil {
		if t.LoginError != nil {
			_, _ = fmt.Fprintf(u.out, "The fresh login after the write failed: %s\n", t.LoginError.Message)
		}
		switch {
		case t.Outcome == v1alpha1.TrialUndone && !t.UndoneByHost:
			_, _ = fmt.Fprintln(u.out, "Not kept: the changes were undone at once.")
		case t.ConfirmError != nil:
			_, _ = fmt.Fprintf(u.out, "The trial could not be confirmed: %s\nThe host undoes the changes at %s.\n", t.ConfirmError.Message, timestamp(t.ExpiresAt))
		case t.Outcome == v1alpha1.TrialConfirmed:
			_, _ = fmt.Fprintf(u.out, "Trial confirmed (%s): the host keeps the changes.\n", v1alpha1.ApprovalText(t.Approval))
		case t.UndoneByHost:
			_, _ = fmt.Fprintln(u.out, "The host found that its SSH server no longer listened where this target connects, and undid the changes at once.")
		case t.NoTimer:
			_, _ = fmt.Fprintf(u.out, "The changes could not be undone: %s\nThe host's timer was stopped, so nothing will undo them on its own. The files it kept are in /var/lib/lemano/trial on the host.\n",
				t.UndoError.Message)
		default:
			_, _ = fmt.Fprintf(u.out, "The changes could not be undone at once; if the host's timer is still armed it undoes them at %s. Run lemano discover %s after that to record it.\n",
				timestamp(t.ExpiresAt), resp.Plan.Target)
		}
	}
	if a := resp.After; a != nil {
		switch {
		case a.Error != nil:
			_, _ = fmt.Fprintf(u.out, "The pass after the revert failed: %s\n", a.Error.Message)
		case a.Generation != nil:
			_, _ = fmt.Fprintf(u.out, "The pass after it recorded generation %d.\n", *a.Generation)
		default:
			_, _ = fmt.Fprintln(u.out, "The pass after it found nothing new to record.")
		}
	}
}

// changeName is how a change is named in the text: a file by its path, a
// kernel parameter by its key, a reload by its unit.
func changeName(c v1alpha1.RevertChange) string {
	kind, id, _ := strings.Cut(c.ID, "/")
	switch kind {
	case "Service":
		if id == "ufw" {
			return "ufw (ufw reload)"
		}
		return id + ".service (reload)"
	case "Sysctl":
		return id + " (sysctl -w)"
	}
	return escapeControl(id)
}

// printRevertPlan writes the preview: files, kernel parameters, reloads,
// the kinds not reverted, the trial.
func printRevertPlan(out io.Writer, p *v1alpha1.RevertPlan) {
	_, _ = fmt.Fprintf(out, "%s: revert to generation %d (live state read just now, generation %d)\n", p.Target, p.To, p.Live)
	if p.Filtered {
		_, _ = fmt.Fprintln(out, "Only the paths and keys you named are considered.")
	}
	var fileChanges, sysctls, reloads []v1alpha1.RevertChange
	for _, c := range p.Changes {
		switch {
		case strings.HasPrefix(c.ID, "File/"):
			fileChanges = append(fileChanges, c)
		case strings.HasPrefix(c.ID, "Sysctl/"):
			sysctls = append(sysctls, c)
		default:
			reloads = append(reloads, c)
		}
	}
	const indent = "      "
	st := styleOf(out)
	if len(fileChanges) > 0 {
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("Files:"))
	}
	for _, c := range fileChanges {
		path := escapeControl(strings.TrimPrefix(c.ID, "File/"))
		sign, what := "~", ""
		switch c.Op {
		case v1alpha1.OpCreate:
			sign, what = "+", " (created again)"
		case v1alpha1.OpDelete:
			sign, what = "-", " (deleted: added since generation "+fmt.Sprint(p.To)+")"
		}
		if c.Skip != "" {
			_, _ = fmt.Fprintf(out, "  ! %s: not reverted: %s\n", path, v1alpha1.SkipText(c.Skip))
			continue
		}
		_, _ = fmt.Fprintln(out, st.Marker(sign, fmt.Sprintf("  %s %s%s", sign, path, what)))
		printFields(out, indent, c.Fields)
		printRevertContent(out, indent, path, p.To, c)
		if len(c.SetsSysctl) > 0 {
			_, _ = fmt.Fprintf(out, "%ssets at boot: %s\n", indent, strings.Join(c.SetsSysctl, ", "))
		}
		if c.Validator != "" {
			_, _ = fmt.Fprintf(out, "%schecked before it replaces the live file (%s)\n", indent, validatorText(c.Validator))
		}
		if len(c.UsedBy) > 0 {
			_, _ = fmt.Fprintf(out, "%sprobably read by: %s (not reloaded unless --reload is given)\n", indent, strings.Join(c.UsedBy, ", "))
		}
		if c.Note != "" {
			_, _ = fmt.Fprintf(out, "%s%s\n", indent, escapeControl(c.Note))
		}
	}
	if len(sysctls) > 0 {
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("Kernel parameters:"))
	}
	for _, c := range sysctls {
		key := escapeControl(strings.TrimPrefix(c.ID, "Sysctl/"))
		_, _ = fmt.Fprintln(out, st.Yellow("  ~ "+key))
		if c.Live != nil {
			if c.Skip != "" {
				_, _ = fmt.Fprintf(out, "%s! live: %s -> %s: not set: %s\n", indent, valueText(c.Live.From), valueText(c.Live.To), v1alpha1.SkipText(c.Skip))
			} else {
				_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Yellow(fmt.Sprintf("~ live: %s -> %s (set with sysctl -w)", valueText(c.Live.From), valueText(c.Live.To))))
			}
		}
		if c.Persisted != nil {
			how := "by reverting " + strings.Join(c.Sources, ", ")
			if len(c.Sources) == 0 {
				how = "no file Lemano keeps sets it"
			}
			_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Yellow(fmt.Sprintf("~ at boot: %s -> %s (%s)", valueText(c.Persisted.From), valueText(c.Persisted.To), escapeControl(how))))
		}
		if len(c.SourcesNotKept) > 0 {
			_, _ = fmt.Fprintf(out, "%s! also set in %s, which Lemano does not keep: not reverted\n", indent, escapeControl(strings.Join(c.SourcesNotKept, ", ")))
		}
	}
	if len(reloads) > 0 {
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("Reloads, after a successful write:"))
		for _, c := range reloads {
			if c.Skip != "" {
				_, _ = fmt.Fprintf(out, "  ! %s: %s\n", changeName(c), v1alpha1.SkipText(c.Skip))
				continue
			}
			_, _ = fmt.Fprintln(out, st.Yellow("  ~ "+changeName(c)))
			if c.Note != "" {
				_, _ = fmt.Fprintf(out, "%s%s\n", indent, escapeControl(c.Note))
			}
		}
	}
	if len(p.NotReverted) > 0 || len(p.KindsNotRead) > 0 {
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("Other kinds that differ, not reverted by this command:"))
		for _, k := range p.NotReverted {
			_, _ = fmt.Fprintf(out, "  %s: %d added, %d removed, %d changed since generation %d\n", k.Kind, k.Added, k.Removed, k.Changed, p.To)
		}
		for _, k := range p.KindsNotRead {
			_, _ = fmt.Fprintf(out, "  %s: not read by the fresh pass\n", k)
		}
	}
	if p.Trial != nil {
		why := "it writes a file that controls access to the host"
		if p.Trial.Asked {
			why = "asked with --trial"
		}
		_, _ = fmt.Fprintf(out, "\nTrial (%s): the host undoes the changes after %s unless you keep them after a fresh login. If the host reboots during the window it undoes them at boot (before SSH starts with systemd; once atd runs with at).\n", why, p.Trial.Window)
	}
	skipped := len(p.Changes) - p.Pending()
	_, _ = fmt.Fprintf(out, "\n%s %d to revert, %d not reverted, as %s.\n", st.Bold("Plan:"), p.Pending(), skipped, p.Privilege)
	if p.PlanDigest != "" {
		_, _ = fmt.Fprintf(out, "Plan digest: %s\n", p.PlanDigest)
	}
}

// printRevertContent writes the content line of a file to revert, with the
// lines that change when the plan carries them.
func printRevertContent(out io.Writer, indent, path string, to int64, c v1alpha1.RevertChange) {
	if !c.ContentChanged {
		return
	}
	cc := c.Content
	st := styleOf(out)
	switch {
	case cc == nil:
		_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Yellow("~ content changes"))
	case cc.Reason != "":
		_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Yellow("~ content changes (not shown: "+v1alpha1.ContentNotShownText(cc.Reason, cc.SecretRule)+")"))
	default:
		_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Yellow("~ content changes"))
		in := indent + "  "
		_, _ = fmt.Fprintf(out, "%s%s\n%s%s\n", in, st.Bold(fmt.Sprintf("--- %s (live)", path)), in, st.Bold(fmt.Sprintf("+++ %s (generation %d)", path, to)))
		for line := range strings.SplitSeq(strings.TrimSuffix(cc.Unified, "\n"), "\n") {
			_, _ = fmt.Fprintf(out, "%s%s\n", in, unifiedLine(st, escapeControl(line)))
		}
		if cc.OmittedLines > 0 {
			_, _ = fmt.Fprintf(out, "%s... %d more lines not shown (%d added, %d removed in all)\n", in, cc.OmittedLines, cc.Added, cc.Removed)
		}
	}
}

func validatorText(v string) string {
	switch v {
	case "sshd":
		return "sshd -t"
	case "sudoers":
		return "visudo -c"
	}
	return v
}

// valueText quotes a kernel parameter's value, "(none)" when there is
// none.
func valueText(v string) string {
	if v == "" {
		return "(none)"
	}
	return fmt.Sprintf("%q", v)
}

// revertOutcome is the exit code of a revert that ran.
func revertOutcome(resp *v1alpha1.RevertResponse) error {
	switch {
	case resp.Cancelled:
		return &exitError{code: ExitError, msg: "revert cancelled", reason: v1alpha1.ReasonCanceled}
	case !resp.Written:
		return nil
	}
	if t := resp.Trial; t != nil {
		at := t.ExpiresAt.UTC().Format(time.RFC3339)
		undone := "the changes were undone at once"
		switch {
		case t.Outcome == v1alpha1.TrialUndone:
		case t.NoTimer:
			undone = "the changes could not be undone and the host's timer was stopped"
		default:
			undone = "if the host's timer is still armed it undoes the changes at " + at
		}
		switch {
		case t.UndoneByHost:
			return &exitError{code: ExitConnection, msg: "the SSH server stopped listening where the target connects; the host undid the changes at once"}
		case t.LoginError != nil:
			return &exitError{code: ExitConnection, msg: "the fresh login after the trial's write failed; " + undone}
		case t.Outcome != v1alpha1.TrialConfirmed:
			return &exitError{code: ExitError, msg: "the trial was not kept; " + undone}
		}
	}
	if resp.Status != "complete" {
		return &exitError{code: ExitPartial, msg: "not every change was applied: see the results above"}
	}
	if a := resp.After; a != nil && a.Error != nil {
		return &exitError{code: codeFor(a.Error.Reason), msg: "the pass after the revert failed: " + a.Error.Message}
	}
	return nil
}

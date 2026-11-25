// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) targetListCommand() *cobra.Command {
	var (
		selector string
		output   string
	)
	cmd := &cobra.Command{
		Use:   "list [-l SELECTOR] [-o json|yaml]",
		Short: "List the targets the store knows",
		Long: `List the targets the store knows, as recorded by their last discover: a
table by default, or the targets as KRM objects with their status with -o.

Selectors match the labels the target files declare and the labels derived
from discovered facts (os, os.version, family, arch).`,
		Example: `  lemano target list
  lemano target list -l env=prod -o json`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			list, err := c.GetTargets(cmd.Context(), v1alpha1.GetTargetsRequest{Selector: selector})
			if err != nil {
				return err
			}
			if output != outputTable {
				return printObject(cmd.OutOrStdout(), output, list)
			}
			return printTargets(cmd, list.Items)
		},
	}
	cmd.Flags().StringVarP(&selector, "selector", "l", "", "label selector: key=value pairs separated by commas, all of which must match")
	addOutputFlag(cmd, &output)
	return cmd
}

func (a *app) targetShowCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "show NAME [-o json|yaml]",
		Short: "Show one target: its last pass, schedule, connection and conditions",
		Long: `Show one target as recorded by its last discover: a table row and the
notes below it (schedule, connection, what the last pass did not read,
conditions) by default, or the target as a KRM object with its status
with -o.`,
		Example: `  lemano target show web-07
  lemano target show web-07 -o yaml`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			t, err := c.GetTarget(cmd.Context(), v1alpha1.GetTargetRequest{Name: args[0]})
			if err != nil {
				return err
			}
			if output != outputTable {
				return printObject(cmd.OutOrStdout(), output, t)
			}
			if err := printTargets(cmd, []v1alpha1.Target{*t}); err != nil {
				return err
			}
			printSchedule(cmd, *t)
			printConnection(cmd.OutOrStdout(), *t)
			printLastPassErrors(cmd, *t)
			printCoverageNotes(cmd, *t)
			printObjectConditions(cmd, *t)
			printNotRead(cmd.OutOrStdout(), *t)
			printBaselineNote(cmd.OutOrStdout(), *t)
			return nil
		},
	}
	addOutputFlag(cmd, &output)
	return cmd
}

func printTargets(cmd *cobra.Command, items []v1alpha1.Target) error {
	st := styleOf(cmd.OutOrStdout())
	t := newTable(cmd.OutOrStdout(), "NAME", "HOST", "FAMILY", "LAST PASS", "NEXT PASS", "RESULT", "GENERATION", "CONDITIONS", "NOTE")
	now := time.Now()
	for _, tg := range items {
		family, last, next, result, gen, conds, note := "-", "-", "-", "-", "-", "-", "-"
		if s := tg.Status; s != nil {
			if s.Facts != nil {
				family = orDash(s.Facts.Family)
			}
			next = nextPass(s.Schedule, now)
			if s.LastPass != nil {
				last = age(s.LastPass.StartedAt, now)
				result = string(s.LastPass.Result)
				note = orDash(passNote(*s.LastPass, s.Coverage))
			}
			if s.LatestGeneration != nil {
				gen = seqOrDash(&s.LatestGeneration.Seq)
			}
			var names []string
			for _, c := range s.Conditions {
				names = append(names, conditionText(st, c.Type))
			}
			if len(names) > 0 {
				conds = strings.Join(names, ",")
			}
		}
		t.row(tg.Metadata.Name, tg.Spec.Connector.Host, family, last, next, result, gen, conds, note)
	}
	return t.flush()
}

// nextPass says when the next pass is due, "in 42m", or how late it is,
// "overdue 3h"; "-" before the first pass.
func nextPass(s *v1alpha1.Schedule, now time.Time) string {
	if s == nil || s.NextPassDue == nil {
		return "-"
	}
	switch {
	case s.Overdue:
		return "overdue " + age(*s.NextPassDue, now)
	case !now.Before(*s.NextPassDue):
		// Due, inside the slack a scheduler's random delay needs.
		return "due"
	}
	return "in " + age(now, *s.NextPassDue)
}

// printSchedule says, below the table of one target, how often a pass is
// expected and, once there has been one, when the next is due.
func printSchedule(cmd *cobra.Command, t v1alpha1.Target) {
	if t.Status == nil || t.Status.Schedule == nil {
		return
	}
	s := t.Status.Schedule
	line := "a pass is expected every " + s.Interval
	if s.NextPassDue != nil {
		line += "; next pass " + nextPass(s, time.Now())
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), line)
}

// printLastPassErrors names, below the table of one target, each thing its
// last pass did not read, so that no gap is silent.
func printLastPassErrors(cmd *cobra.Command, t v1alpha1.Target) {
	if t.Status == nil || t.Status.LastPass == nil {
		return
	}
	out := cmd.OutOrStdout()
	for _, e := range t.Status.LastPass.Errors {
		switch {
		case e.Expected:
			_, _ = fmt.Fprintf(out, "skipped (needs root): %s: %s\n", errorSubject(e), escapeControl(e.Message))
		case e.Accepted && e.Reason == reasonCredentials:
		case e.Accepted:
			_, _ = fmt.Fprintf(out, "not read, accepted (%s): %s: %s\n", e.Reason, errorSubject(e), escapeControl(e.Message))
		default:
			_, _ = fmt.Fprintf(out, "read error: %s: %s\n", errorSubject(e), escapeControl(e.Message))
		}
	}
	printCredentialsCount(out, "", t.Status.LastPass.Errors)
}

// passNote sums up what the last pass did not read: its read errors, what
// it skipped because it needs root, and the kinds the latest generation
// skipped for that reason.
func passNote(p v1alpha1.PassSummary, c *v1alpha1.Coverage) string {
	var notes []string
	if _, other := countErrors(p.Errors); other > 0 {
		notes = append(notes, fmt.Sprintf("%d read error(s)", other))
	}
	if n := skippedNote(p.Errors); n != "" {
		notes = append(notes, n)
	}
	if n := acceptedNote(p.Errors); n != "" {
		notes = append(notes, n)
	}
	if c != nil && len(c.KindsSkipped) > 0 {
		notes = append(notes, "kinds skipped: "+strings.Join(c.KindsSkipped, ","))
	}
	if c != nil && len(c.KindsUnsupported) > 0 {
		notes = append(notes, "kinds not supported: "+strings.Join(c.KindsUnsupported, ","))
	}
	return strings.Join(notes, "; ")
}

// printCoverageNotes names, below the table of one target, each kind the
// latest generation did not read because the host cannot have it. (What
// was skipped because it needs root is listed with the pass's errors.)
func printCoverageNotes(cmd *cobra.Command, t v1alpha1.Target) {
	if t.Status == nil || t.Status.Coverage == nil {
		return
	}
	for _, kind := range t.Status.Coverage.KindsUnsupported {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", kind, v1alpha1.KindStateText(v1alpha1.KindStateUnsupported))
	}
}

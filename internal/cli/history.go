// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) historyCommand() *cobra.Command {
	var (
		req    v1alpha1.HistoryRequest
		output string
	)
	cmd := &cobra.Command{
		Use:   "history NAME [--passes]",
		Short: "Show a target's generations, and its passes and blind windows",
		Example: `  lemano history web-07
  lemano history web-07 --passes
  lemano history web-07 -o json`,
		Long: `Show a target's generations, oldest first. With --passes, also show every
discovery pass, and the blind windows: the periods in which the target was
not seen, from the last pass that reached it to the next one. A window opens
when no pass succeeded for two intervals, the interval being the target's
spec.discovery.interval (one hour by default). Passes that found the target
unreachable are counted in the window they fall in.`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			req.Name = args[0]
			c, err := a.getClient()
			if err != nil {
				return err
			}
			h, err := c.History(cmd.Context(), req)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if output != outputTable {
				return printObject(out, output, h)
			}
			return printHistory(cmd, h, req.Passes)
		},
	}
	cmd.Flags().BoolVar(&req.Passes, "passes", false, "also show every pass and the blind windows")
	addOutputFlag(cmd, &output)
	return cmd
}

func printHistory(cmd *cobra.Command, h *v1alpha1.History, passes bool) error {
	out := cmd.OutOrStdout()
	if len(h.Generations) == 0 {
		_, _ = fmt.Fprintf(out, "%s has no generations yet\n", h.Target)
	} else {
		t := newTable(out, "SEQ", "CREATED", "TRIGGER", "STATUS", "SUMMARY")
		// A run that wrote no generation is a line of its own, with no
		// seq, in time order among the generations.
		runs := h.Runs
		emitRuns := func(before *time.Time) {
			for len(runs) > 0 && (before == nil || runs[0].StartedAt.Before(*before)) {
				if r := runs[0]; r.Generation == nil {
					t.row("-", timestamp(r.StartedAt), v1alpha1.TriggerRun, string(r.Result), r.Summary)
				}
				runs = runs[1:]
			}
		}
		for _, g := range h.Generations {
			emitRuns(&g.CreatedAt)
			t.row(strconv.FormatInt(g.Seq, 10), timestamp(g.CreatedAt), g.Trigger, g.Status, g.Summary)
		}
		emitRuns(nil)
		if err := t.flush(); err != nil {
			return err
		}
	}
	if !passes {
		return nil
	}
	_, _ = fmt.Fprintln(out, "\nPasses:")
	t := newTable(out, "PASS", "STARTED", "DURATION", "RESULT", "PRIVILEGE", "REBOOTED", "PACKAGES", "GENERATION", "ERRORS")
	for _, p := range h.Passes {
		rebooted := "-"
		if p.Rebooted {
			rebooted = "yes"
		}
		var errs []string
		for _, e := range p.Errors {
			switch {
			case e.Expected:
				errs = append(errs, errorSubject(e)+": skipped (needs root)")
			case e.Accepted:
				errs = append(errs, errorSubject(e)+": accepted ("+e.Reason+")")
			default:
				errs = append(errs, errorSubject(e))
			}
		}
		t.row(p.ID, timestamp(p.StartedAt), (time.Duration(p.DurationMs) * time.Millisecond).String(),
			string(p.Result), orDash(p.Privilege), rebooted, orDash(p.PackageCheck), seqOrDash(p.Generation), orDash(strings.Join(errs, ", ")))
	}
	if err := t.flush(); err != nil {
		return err
	}
	if h.LastFullPackageCheck != nil {
		_, _ = fmt.Fprintf(out, "\nLast full package check: %s\n", timestamp(*h.LastFullPackageCheck))
	}
	_, _ = fmt.Fprintf(out, "\nBlind windows (a window opens after two intervals of %s without a successful pass):\n", h.Interval)
	if len(h.BlindWindows) == 0 {
		_, _ = fmt.Fprintln(out, "none")
		return nil
	}
	t = newTable(out, "FROM", "TO", "UNREACHABLE PASSES")
	for _, w := range h.BlindWindows {
		to := "(not reached since)"
		if w.To != nil {
			to = timestamp(*w.To)
		}
		t.row(timestamp(w.From), to, strconv.Itoa(w.UnreachablePasses))
	}
	return t.flush()
}

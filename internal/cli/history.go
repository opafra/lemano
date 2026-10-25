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
		Long: `Show a target's generations, oldest first. With --passes, also show every
discovery pass, and the blind windows: the periods in which the target could
not be reached, from the last pass that saw it to the next one.`,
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
		for _, g := range h.Generations {
			t.row(strconv.FormatInt(g.Seq, 10), timestamp(g.CreatedAt), g.Trigger, g.Status, g.Summary)
		}
		if err := t.flush(); err != nil {
			return err
		}
	}
	if !passes {
		return nil
	}
	_, _ = fmt.Fprintln(out, "\nPasses:")
	t := newTable(out, "PASS", "STARTED", "DURATION", "RESULT", "PRIVILEGE", "REBOOTED", "GENERATION", "ERRORS")
	for _, p := range h.Passes {
		rebooted := "-"
		if p.Rebooted {
			rebooted = "yes"
		}
		var errs []string
		for _, e := range p.Errors {
			if e.Expected {
				errs = append(errs, errorSubject(e)+": skipped (needs root)")
			} else {
				errs = append(errs, errorSubject(e))
			}
		}
		t.row(p.ID, timestamp(p.StartedAt), (time.Duration(p.DurationMs) * time.Millisecond).String(),
			string(p.Result), orDash(p.Privilege), rebooted, seqOrDash(p.Generation), orDash(strings.Join(errs, ", ")))
	}
	if err := t.flush(); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, "\nBlind windows:")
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

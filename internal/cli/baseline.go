// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) baselineCommand() *cobra.Command {
	var (
		output string
		show   bool
	)
	cmd := &cobra.Command{
		Use:   "baseline NAME [SEQ]",
		Short: "Accept a generation as a target's baseline",
		Long: `Accept generation SEQ of a target, or its latest generation, as the
target's baseline: the reference its later generations are compared with.
The baseline points to the generation; nothing is copied, and history is
not changed. A generation that already is the baseline is left as it is,
and the baseline is shown.

Each object of a later generation is then in sync (the same as in the
baseline), changed, added (not in the baseline) or missing (in the
baseline, no longer seen). lemano diff NAME --baseline lists them, and
lemano get target NAME counts them.`,
		Example: `  lemano baseline web-07
  lemano baseline web-07 3
  lemano baseline web-07 --show`,
		Args: rangeArgs("NAME", "SEQ"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			req := v1alpha1.BaselineRequest{Name: args[0], Show: show}
			if len(args) == 2 {
				if show {
					return usagef("give a generation to set the baseline, or --show, not both")
				}
				seq, err := parseSeq(args[1])
				if err != nil {
					return err
				}
				req.Seq = &seq
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.Baseline(cmd.Context(), req)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if output != outputTable {
				return printObject(out, output, resp)
			}
			return printBaseline(out, resp)
		},
	}
	cmd.Flags().BoolVar(&show, "show", false, "only show the baseline, changing nothing")
	addOutputFlag(cmd, &output)
	return cmd
}

// rangeArgs accepts the named arguments, the last of them optional.
func rangeArgs(names ...string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) < len(names)-1 || len(args) > len(names) {
			return usagef("want %d or %d argument(s): %s [%s]; got %d", len(names)-1, len(names),
				strings.Join(names[:len(names)-1], " "), names[len(names)-1], len(args))
		}
		return nil
	}
}

func printBaseline(out io.Writer, r *v1alpha1.BaselineResponse) error {
	b := r.Baseline
	if b == nil {
		_, err := fmt.Fprintf(out, "%s has no baseline; accept a generation with: lemano baseline %s [SEQ]\n", r.Target, r.Target)
		return err
	}
	how := "unchanged, set " + b.SetAt.UTC().Format(time.RFC3339)
	if r.Set {
		how = "accepted now"
	}
	if b.SetBy != "" {
		how += " by " + b.SetBy
	}
	_, _ = fmt.Fprintf(out, "Baseline of %s: generation %d (%s)\n", r.Target, b.Seq, how)
	_, err := fmt.Fprintf(out, "Against it, %s\n", baselineCounts(r.Target, *b))
	return err
}

// printBaselineNote says, below the table of one target, which generation
// is its baseline and how the latest compares with it.
func printBaselineNote(out io.Writer, t v1alpha1.Target) {
	if t.Status == nil || t.Status.Baseline == nil {
		return
	}
	b := *t.Status.Baseline
	_, _ = fmt.Fprintf(out, "baseline: generation %d; %s\n", b.Seq, baselineCounts(t.Metadata.Name, b))
}

// baselineCounts says in one line how the latest generation compares with
// the baseline.
func baselineCounts(target string, b v1alpha1.BaselineStatus) string {
	s := fmt.Sprintf("generation %d has %d in sync, %d changed, %d added, %d missing",
		b.Generation, b.InSync, b.Changed, b.Added, b.Missing)
	if b.Changed+b.Added+b.Missing > 0 {
		s += "; see: lemano diff " + target + " --baseline"
	}
	return s
}

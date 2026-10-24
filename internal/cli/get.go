// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) getCommand() *cobra.Command {
	var (
		selector string
		output   string
	)
	cmd := &cobra.Command{
		Use:   "get targets|target [NAME] [-l SELECTOR] [-o json|yaml]",
		Short: "Show the targets the store knows",
		Long: `Show the targets the store knows, as recorded by their last discover: a
table by default, or the targets as KRM objects with their status with -o.

Selectors match the labels the target files declare and the labels derived
from discovered facts (os, os.version, family, arch).`,
		Example: `  lemano get targets
  lemano get targets -l family=debian
  lemano get target web-07 -o yaml`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 || len(args) > 2 {
				return usagef("want a resource type, targets or target, and optionally a name")
			}
			if args[0] != "targets" && args[0] != "target" {
				return usagef("unknown resource type %q: want targets or target", args[0])
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			if len(args) == 2 && selector != "" {
				return usagef("give a target name or a selector (-l), not both")
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(args) == 2 {
				t, err := c.GetTarget(cmd.Context(), v1alpha1.GetTargetRequest{Name: args[1]})
				if err != nil {
					return err
				}
				if output != outputTable {
					return printObject(out, output, t)
				}
				return printTargets(cmd, []v1alpha1.Target{*t})
			}
			list, err := c.GetTargets(cmd.Context(), v1alpha1.GetTargetsRequest{Selector: selector})
			if err != nil {
				return err
			}
			if output != outputTable {
				return printObject(out, output, list)
			}
			return printTargets(cmd, list.Items)
		},
	}
	cmd.Flags().StringVarP(&selector, "selector", "l", "", "label selector: key=value pairs separated by commas, all of which must match")
	addOutputFlag(cmd, &output)
	return cmd
}

func printTargets(cmd *cobra.Command, items []v1alpha1.Target) error {
	t := newTable(cmd.OutOrStdout(), "NAME", "HOST", "FAMILY", "LAST PASS", "RESULT", "GENERATION", "CONDITIONS")
	now := time.Now()
	for _, tg := range items {
		family, last, result, gen, conds := "-", "-", "-", "-", "-"
		if s := tg.Status; s != nil {
			if s.Facts != nil {
				family = orDash(s.Facts.Family)
			}
			if s.LastPass != nil {
				last = age(s.LastPass.StartedAt, now)
				result = string(s.LastPass.Result)
			}
			if s.LatestGeneration != nil {
				gen = seqOrDash(&s.LatestGeneration.Seq)
			}
			var names []string
			for _, c := range s.Conditions {
				names = append(names, c.Type)
			}
			if len(names) > 0 {
				conds = strings.Join(names, ",")
			}
		}
		t.row(tg.Metadata.Name, tg.Spec.Connector.Host, family, last, result, gen, conds)
	}
	return t.flush()
}

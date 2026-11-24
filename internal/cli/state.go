// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"github.com/spf13/cobra"
)

func (a *app) stateCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "state",
		Short: "List, show and export the recorded state of a target",
		Example: `  lemano state list web-07 --flagged
  lemano state list -A -l env=prod
  lemano state show web-07 Package/nginx
  lemano state pull web-07 --out web-07.yaml`,
		Args: exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("state needs a subcommand: list, show or pull")
		},
	}
	cmd.AddCommand(a.stateListCommand(), a.stateShowCommand(), a.statePullCommand())
	return cmd
}

func (a *app) stateListCommand() *cobra.Command {
	var (
		selector string
		output   string
		objects  objectFlags
		all      bool
	)
	cmd := &cobra.Command{
		Use:   "list [NAME | -A [-l SELECTOR]] [-o json|yaml]",
		Short: "List the objects a generation of a target holds",
		Long: `"state list NAME" lists the objects a target's generation holds (the
latest, or the one --generation names) with the conditions and notes their
kinds declare. They are computed when shown from what was recorded, never
stored. With -o, each object carries its stored status.

"state list -A" lists the objects of the latest generation of every
target, or of those -l selects, with a TARGET column; with -o, each object
names its target. It takes no name and no --generation. Targets that have
no generation yet are left out.`,
		Example: `  lemano state list web-07 --flagged
  lemano state list web-07 --kind Sysctl --generation 3
  lemano state list -A --flagged
  lemano state list -A -l env=prod --kind Package -o json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			switch {
			case all && name != "":
				return usagef("give a target name or -A, not both")
			case all && cmd.Flags().Changed("generation"):
				return usagef("--generation names a generation of one target: it cannot be combined with -A")
			case !all && name == "":
				return usagef("want the name of a target, or -A for the objects of every target: lemano state list NAME | lemano state list -A")
			case !all && selector != "":
				return usagef("-l selects among all targets: give it with -A, or give a target name alone")
			}
			if all {
				return a.stateListAll(cmd, selector, output, objects)
			}
			return a.stateListOne(cmd, name, output, objects)
		},
	}
	cmd.Flags().StringVarP(&selector, "selector", "l", "", "label selector with -A: key=value pairs separated by commas, all of which must match")
	cmd.Flags().BoolVarP(&all, "all-targets", "A", false, "list the objects of every target's latest generation (with -l, of the targets it selects)")
	cmd.Flags().StringVarP(&objects.kind, "kind", "k", "", "keep only the objects of this kind")
	cmd.Flags().Int64VarP(&objects.generation, "generation", "g", -1, "the generation to show (default: the latest)")
	cmd.Flags().BoolVar(&objects.flagged, "flagged", false, "keep only the objects that have a condition or a note")
	addOutputFlag(cmd, &output)
	return cmd
}

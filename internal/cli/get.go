// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"github.com/spf13/cobra"
)

func (a *app) getCommand() *cobra.Command {
	var (
		selector string
		output   string
		objects  objectFlags
		all      bool
	)
	cmd := &cobra.Command{
		Use:   "get objects [NAME] [-l SELECTOR] [-o json|yaml]",
		Short: "Show the objects of a target",
		Long: `"get objects NAME" lists the objects a target's generation holds (the
latest, or the one --generation names) with the conditions and notes their
kinds declare. They are computed when shown from what was recorded, never
stored. With -o, each object carries its stored status.

"get objects -A" lists the objects of the latest generation of every
target, or of those -l selects, with a TARGET column; with -o, each object
names its target. It takes no name and no --generation. Targets that have
no generation yet are left out.`,
		Example: `  lemano get objects web-07 --flagged
  lemano get objects web-07 --kind Sysctl --generation 3
  lemano get objects -A --flagged
  lemano get objects -A -l env=prod --kind Package -o json`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 || len(args) > 2 || args[0] != "objects" {
				return usagef("want: objects, and optionally a target name")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			name := ""
			if len(args) == 2 {
				name = args[1]
			}
			switch {
			case all && name != "":
				return usagef("give a target name or -A, not both")
			case all && cmd.Flags().Changed("generation"):
				return usagef("--generation names a generation of one target: it cannot be combined with -A")
			case !all && name == "":
				return usagef("want the name of a target, or -A for the objects of every target: lemano get objects NAME | lemano get objects -A")
			}
			if all {
				return a.getAllObjects(cmd, selector, output, objects)
			}
			return a.getObjects(cmd, name, output, objects)
		},
	}
	cmd.Flags().StringVarP(&selector, "selector", "l", "", "label selector: key=value pairs separated by commas, all of which must match")
	cmd.Flags().BoolVarP(&all, "all-targets", "A", false, "get objects: list the objects of every target's latest generation (with -l, of the targets it selects)")
	cmd.Flags().StringVarP(&objects.kind, "kind", "k", "", "get objects: keep only the objects of this kind")
	cmd.Flags().Int64VarP(&objects.generation, "generation", "g", -1, "get objects: the generation to show (default: the latest)")
	cmd.Flags().BoolVar(&objects.flagged, "flagged", false, "get objects: keep only the objects that have a condition or a note")
	addOutputFlag(cmd, &output)
	return cmd
}

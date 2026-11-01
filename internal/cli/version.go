// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

func (a *app) versionCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print the version of Lemano and of its formats",
		Example: `  lemano version
  lemano version -o json`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			v, err := c.Version(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if output != outputTable {
				return printObject(out, output, v)
			}
			_, err = fmt.Fprintf(out, "lemano %s\nwire format %d, identity script %s\nstore schema %d, generation format %d\nbuilt with %s\n",
				v.Engine, v.Wire, v.Script, v.StoreSchema, v.GenerationFormat, v.Go)
			return err
		},
	}
	addOutputFlag(cmd, &output)
	return cmd
}

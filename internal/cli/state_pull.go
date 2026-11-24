// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) statePullCommand() *cobra.Command {
	var (
		output     string
		generation int64
		outFile    string
	)
	cmd := &cobra.Command{
		Use:   "pull NAME [-g N] [-o json|yaml] [--out FILE]",
		Short: "Export the whole recorded state of a target",
		Long: `Export the whole state of one generation of a target (the latest, or the
one -g names): the facts the generation records and every object with its
stored status, with the conditions and notes its kind declares. The
document is a StateList; docs/reference/lemano/state.md describes it.

It is YAML by default, as a state meant to be read and kept; -o json
gives JSON. Sensitive fields hold keyed hashes, never their values, and
the content of files is not part of it, as with lemano state list -o.

With --out the document goes to FILE instead of standard output, and
nothing else is printed. FILE is replaced atomically, a reader sees the
old file or the new one whole, and is readable by its owner alone: it
describes a server.`,
		Example: `  lemano state pull web-07 > web-07.yaml
  lemano state pull web-07 --out state/web-07.yaml
  lemano state pull web-07 -g 3 -o json | jq '.items | length'`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if output == outputTable {
				output = outputYAML
			}
			if err := checkOutput(output); err != nil {
				return err
			}
			req := v1alpha1.StateRequest{Name: args[0]}
			if cmd.Flags().Changed("generation") {
				if generation < 0 {
					return usagef("%d is not a generation number (0, 1, 2, ...)", generation)
				}
				req.Generation = &generation
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			state, err := c.GetState(cmd.Context(), req)
			if err != nil {
				return err
			}
			if outFile == "" {
				return printObject(cmd.OutOrStdout(), output, state)
			}
			var buf bytes.Buffer
			if err := printObject(&buf, output, state); err != nil {
				return err
			}
			return writePrivateFileAtomic(outFile, buf.Bytes())
		},
	}
	cmd.Flags().Int64VarP(&generation, "generation", "g", -1, "the generation to export (default: the latest)")
	cmd.Flags().StringVarP(&output, "output", "o", outputTable, "output format: yaml or json (default: yaml)")
	cmd.Flags().StringVar(&outFile, "out", "", "write the document to this file, replacing it atomically, readable by its owner alone")
	return cmd
}

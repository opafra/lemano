// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) verifyCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "verify NAME",
		Short: "Check a target's hash chain",
		Example: `  lemano verify web-07
  lemano verify web-07 -o json`,
		Long: `Walk a target's generations from generation 0 and check each against its
hash and its parent's, with the object records and blobs it refers to.
The first break is reported and the exit code is 6.`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			r, err := c.Verify(cmd.Context(), v1alpha1.VerifyRequest{Name: args[0]})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if output != outputTable {
				if err := printObject(out, output, r); err != nil {
					return err
				}
			} else if r.OK {
				_, _ = fmt.Fprintf(out, "%s: the chain verifies: %d generation(s), %d object(s), %d blob(s); no errors were found\n",
					r.Target, r.Generations, r.Objects, r.Blobs)
			} else {
				_, _ = fmt.Fprintf(out, "%s: the chain is broken at generation %d (%s): %s\n",
					r.Target, r.Break.Seq, r.Break.Kind, r.Break.Detail)
				_, _ = fmt.Fprintf(out, "%d generation(s) before it verify\n", r.Generations)
			}
			if !r.OK {
				return &exitError{code: ExitIntegrity, msg: fmt.Sprintf("%s: the history does not verify", r.Target)}
			}
			return nil
		},
	}
	addOutputFlag(cmd, &output)
	return cmd
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) targetConfirmIdentityCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "confirm-identity NAME",
		Short: "Accept a target's new machine identity",
		Example: `  lemano target confirm-identity web-07
  lemano target show web-07`,
		Long: `Accept the new machine identity of a target that carries the
IdentityChanged condition, after a reinstall or a replacement. The next
discover records the new facts as a generation, which starts the target's
new identity in its history.`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.ConfirmIdentity(cmd.Context(), v1alpha1.ConfirmIdentityRequest{Name: args[0]})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Confirmed the new identity of %s: new targetUid %s (was %s); the next discover records it as a generation\n",
				resp.Target, resp.TargetUID, resp.PreviousTargetUID)
			return err
		},
	}
}

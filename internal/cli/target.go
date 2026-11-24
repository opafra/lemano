// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"github.com/spf13/cobra"
)

func (a *app) targetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "target",
		Short: "List and show targets, re-pin a host key, confirm a new identity or end a trial",
		Example: `  lemano target list
  lemano target show web-07
  lemano target rekey web-07 --fingerprint SHA256:Qx3...
  lemano target confirm-identity web-07
  lemano target end-trial web-07 --undo`,
		Args: exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("target needs a subcommand: list, show, rekey, confirm-identity or end-trial")
		},
	}
	cmd.AddCommand(a.targetListCommand(), a.targetShowCommand(), a.targetRekeyCommand(), a.targetConfirmIdentityCommand(), a.targetEndTrialCommand())
	return cmd
}

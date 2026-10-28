// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"github.com/spf13/cobra"
)

func (a *app) targetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "target",
		Short: "Re-pin a target's host key, confirm its new identity or end a trial",
		Args:  exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("target needs a subcommand: rekey, confirm-identity or end-trial")
		},
	}
	cmd.AddCommand(a.targetRekeyCommand(), a.targetConfirmIdentityCommand(), a.targetEndTrialCommand())
	return cmd
}

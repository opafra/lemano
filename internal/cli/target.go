// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"github.com/spf13/cobra"
)

func (a *app) targetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "target",
		Short: "Import targets, re-pin a target's host key or confirm its new identity",
		Args:  exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("target needs a subcommand: import, rekey or confirm-identity")
		},
	}
	cmd.AddCommand(a.targetImportCommand(), a.targetRekeyCommand(), a.targetConfirmIdentityCommand(), a.targetEndTrialCommand())
	return cmd
}

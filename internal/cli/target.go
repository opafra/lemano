// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"github.com/spf13/cobra"
)

func (a *app) targetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "target",
		Short: "Re-pin a target's host key or confirm its new identity",
		Args:  exactArgs(),
		RunE: func(*cobra.Command, []string) error {
			return usagef("target needs a subcommand: rekey or confirm-identity")
		},
	}
	cmd.AddCommand(a.targetRekeyCommand(), a.targetConfirmIdentityCommand())
	return cmd
}

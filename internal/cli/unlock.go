// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) unlockCommand() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "unlock NAME --force",
		Short: "Release a target's lock left by a command that is gone",
		Example: `  lemano unlock web-07 --force
  lemano discover web-07`,
		Long: `Release the lock on a target, whoever holds it. It does not touch the
target or its history.

Use it only when the command that holds the lock is no longer running: a
lock released under a running discover lets a second writer in. --force is
required to say so.`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !force {
				return usagef("unlock releases a lock another command may still hold; check that it is gone, then add --force")
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.Unlock(cmd.Context(), v1alpha1.UnlockRequest{Name: args[0]})
			if err != nil {
				return err
			}
			h := resp.Holder
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Released the lock on %s held by %s@%s (pid %d, %s, since %s)\n",
				resp.Target, h.User, h.Hostname, h.PID, h.Command, h.AcquiredAt.UTC().Format(time.RFC3339))
			return err
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "release the lock even though another command may hold it")
	return cmd
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) targetRekeyCommand() *cobra.Command {
	var req v1alpha1.RekeyRequest
	cmd := &cobra.Command{
		Use:   "rekey NAME --fingerprint SHA256:...",
		Short: "Pin a target's new host key, given its exact fingerprint",
		Long: `Replace the host key pinned for a target with the key it presents now, but
only if that key's fingerprint is exactly the one given. Get the
fingerprint from a trusted channel, for example by running
ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub on the host's console.

The target's connection settings come from the copy the store keeps from
its last discover, or from the target files with -f.`,
		Example: `  lemano target rekey web-07 --fingerprint SHA256:Qx3...`,
		Args:    exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if req.Fingerprint == "" {
				return usagef("--fingerprint is required")
			}
			req.Name = args[0]
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.RekeyTarget(cmd.Context(), req)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Pinned %s %s for %s\n", resp.HostKey.Type, resp.HostKey.Fingerprint, resp.Target)
			return err
		},
	}
	cmd.Flags().StringVar(&req.Fingerprint, "fingerprint", "", "the new host key's SHA-256 fingerprint, as ssh-keygen -l prints it")
	cmd.Flags().StringVarP(&req.Filename, "filename", "f", "", "read the target from this file or directory instead of the store")
	return cmd
}

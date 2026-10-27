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
its last discover, or from the target files with -f, with the settings it
leaves out read from your ssh configuration as discover reads them.

With --jump, the key re-pinned is that of one of the target's jump hosts,
named as host:port (or host, for port 22) as discover's error shows it.
The jump hosts before it must present their pinned keys.

A new host key and a new machine ID are confirmed separately: if the
machine was reinstalled, the next discover also reports IdentityChanged,
to be confirmed with lemano target confirm-identity.`,
		Example: `  lemano target rekey web-07 --fingerprint SHA256:Qx3...
  lemano target rekey web-07 --jump bastion.example.com:22 --fingerprint SHA256:k9T...`,
		Args: exactArgs("NAME"),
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
			out := cmd.OutOrStdout()
			if resp.Jump != "" {
				_, err = fmt.Fprintf(out, "Pinned %s %s for jump host %s of %s\n", resp.HostKey.Type, resp.HostKey.Fingerprint, resp.Jump, resp.Target)
				return err
			}
			_, _ = fmt.Fprintf(out, "Pinned %s %s for %s\n", resp.HostKey.Type, resp.HostKey.Fingerprint, resp.Target)
			_, err = fmt.Fprintf(out, "\nNote: a reinstalled or replaced machine usually has a new machine ID as well.\n"+
				"If so, the next discover reports IdentityChanged and records nothing until\n"+
				"you confirm the new identity with: lemano target confirm-identity %s\n", resp.Target)
			return err
		},
	}
	cmd.Flags().StringVar(&req.Fingerprint, "fingerprint", "", "the new host key's SHA-256 fingerprint, as ssh-keygen -l prints it")
	cmd.Flags().StringVarP(&req.Filename, "filename", "f", "", "read the target from this file or directory instead of the store")
	cmd.Flags().StringVar(&req.Jump, "jump", "", "re-pin this jump host of the target (host:port) instead of the target itself")
	return cmd
}

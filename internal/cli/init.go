// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
)

func (a *app) initCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create the store and its key",
		Example: `  lemano init
  lemano --store /var/lib/lemano/lemano.db init`,
		Long: `Create the store and the key file that seals it.

The key file is written to $XDG_CONFIG_HOME/lemano/key (default
~/.config/lemano/key) with mode 0600; an existing key file is used, never
replaced. With ` + client.EnvPassphrase + ` set, the store is sealed by that
passphrase instead and no key file is written. An existing store is never
replaced.`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.Init(cmd.Context(), v1alpha1.InitRequest{})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "Created the store at %s\n", resp.StorePath)
			if resp.KeyPath == "" {
				_, _ = fmt.Fprintf(out, "\nThe store is sealed by the passphrase in %s.\n", client.EnvPassphrase)
				_, _ = fmt.Fprintln(out, "The store is unrecoverable without it: keep it in a password manager.")
				return nil
			}
			if resp.KeyCreated {
				_, _ = fmt.Fprintf(out, "Created the key file at %s (mode 0600)\n", resp.KeyPath)
			} else {
				_, _ = fmt.Fprintf(out, "Sealed the store with the existing key file %s\n", resp.KeyPath)
			}
			_, _ = fmt.Fprintln(out, "\nThe store is unrecoverable without this key. Back up the key file now,")
			_, _ = fmt.Fprintln(out, "and keep the copy apart from the store and its backups: a printed copy works,")
			_, _ = fmt.Fprintln(out, "as the key is one line of text with a checksum.")
			return nil
		},
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/term"
)

// maxSecretInput is the largest value read for a secret.
const maxSecretInput = 64 << 10

func (a *app) secretCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "secret",
		Short: "Store passwords and keys in Lemano's encrypted store",
		Example: `  lemano secret set ssh/web-07-sudo
  lemano secret list
  lemano secret delete ssh/web-07-sudo`,
		Long: `Store passwords and private keys in Lemano's store, encrypted with its key,
for target files to name as secret://NAME in spec.connector.password,
spec.connector.sudoPassword and spec.connector.credential.

A value is read from the terminal without echo, or from standard input with
--from-stdin; never from an argument or an environment variable. No command
prints a value back.

A name is one or more parts separated by '/', each of letters, digits, '.',
'-', '_' and '@', at most 256 characters; names are case-sensitive.`,
		RunE: func(*cobra.Command, []string) error {
			return usagef("secret needs a subcommand: set, list or delete")
		},
	}
	cmd.AddCommand(a.secretSetCommand(), a.secretListCommand(), a.secretDeleteCommand())
	return cmd
}

func (a *app) secretSetCommand() *cobra.Command {
	var fromStdin bool
	cmd := &cobra.Command{
		Use:   "set NAME [--from-stdin]",
		Short: "Store a secret, replacing one of the same name",
		Example: `  lemano secret set ssh/web-07-sudo
  lemano secret set ssh/deploy-key --from-stdin < ~/.ssh/deploy_key`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			value, err := a.readSecretValue(fromStdin, args[0])
			if err != nil {
				return err
			}
			defer clear(value)
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.SetSecret(cmd.Context(), v1alpha1.SetSecretRequest{Name: args[0], Value: value})
			if err != nil {
				return err
			}
			verb := "stored"
			if resp.Replaced {
				verb = "replaced"
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Secret %s %s; name it as secret://%s\n", resp.Name, verb, resp.Name)
			return err
		},
	}
	cmd.Flags().BoolVar(&fromStdin, "from-stdin", false, "read the value from standard input instead of the terminal")
	return cmd
}

// readSecretValue reads a secret's value from standard input, or from the
// terminal without echo, typed twice.
func (a *app) readSecretValue(fromStdin bool, name string) ([]byte, error) {
	if fromStdin {
		b, err := io.ReadAll(io.LimitReader(a.opts.Stdin, maxSecretInput+1))
		if err != nil {
			clear(b)
			return nil, fmt.Errorf("read the value from standard input: %w", err)
		}
		if len(b) > maxSecretInput {
			clear(b)
			return nil, usagef("the value is longer than %d bytes", maxSecretInput)
		}
		// One final line ending is the input's, not the value's.
		v := bytes.TrimSuffix(b, []byte("\n"))
		v = bytes.TrimSuffix(v, []byte("\r"))
		if len(v) == 0 {
			clear(b)
			return nil, usagef("standard input is empty: no value to store")
		}
		return v, nil
	}
	read := a.opts.ReadPassword
	if read == nil {
		read = term.ReadPassword
	}
	first, err := read("Value of " + name + ": ")
	if errors.Is(err, term.ErrNoTerminal) {
		return nil, usagef("no terminal to ask for the value on: give it on standard input with --from-stdin")
	}
	if err != nil {
		return nil, err
	}
	second, err := read("Again: ")
	if err != nil {
		clear(first)
		return nil, err
	}
	defer clear(second)
	if subtle.ConstantTimeCompare(first, second) != 1 {
		clear(first)
		return nil, usagef("the two values differ: nothing stored")
	}
	if len(first) == 0 {
		return nil, usagef("the value is empty: nothing stored")
	}
	return first, nil
}

func (a *app) secretListCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "list [-o json|yaml]",
		Short: "List the stored secrets by name, never their values",
		Example: `  lemano secret list
  lemano secret list -o json`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			list, err := c.ListSecrets(cmd.Context())
			if err != nil {
				return err
			}
			if output != outputTable {
				return printObject(cmd.OutOrStdout(), output, list)
			}
			t := newTable(cmd.OutOrStdout(), "NAME", "CREATED", "UPDATED")
			for _, s := range list.Items {
				t.row(s.Name, s.CreatedAt.Format(time.RFC3339), s.UpdatedAt.Format(time.RFC3339))
			}
			return t.flush()
		},
	}
	addOutputFlag(cmd, &output)
	return cmd
}

func (a *app) secretDeleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete NAME",
		Short: "Remove a stored secret",
		Example: `  lemano secret delete ssh/web-07-sudo
  lemano secret list`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.getClient()
			if err != nil {
				return err
			}
			resp, err := c.DeleteSecret(cmd.Context(), v1alpha1.DeleteSecretRequest{Name: args[0]})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Secret %s deleted\n", resp.Name)
			return err
		},
	}
}

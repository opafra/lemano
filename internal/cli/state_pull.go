// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/encode"
)

func (a *app) statePullCommand() *cobra.Command {
	var (
		output      string
		generation  int64
		outFile     string
		outDir      string
		all         bool
		inlineLimit int64
	)
	cmd := &cobra.Command{
		Use:   "pull NAME [--all] [-g N] [-o json|yaml] [--out FILE | --out-dir DIR] [--inline-limit BYTES]",
		Short: "Write the declaration of a server from what was read on it",
		Long: `Write the declaration of a target: the document someone would have
written to define the server, from one generation of what was read on it
(the latest, or the one -g names). It is a Spec, with a group for each
kind: the resources of the kind that define the server (the same ones
lemano state list lists), each with the fields its kind declares that
differ from the kind's defaults. What most resources of a kind share is
written once as the group's defaults, resources that equal the defaults
are only named, and the others are items with what differs. What is only
observed (hashes, times, counters) is not part of it.
docs/reference/lemano/state.md describes it.

An item that differs from the baseline has a comment above it that says
in which generation it changed and by whom, as recorded. The objects
that are counted and not listed are summed up, with the rule, in
comments at the head of the document. A value that is sensitive is never
written: the field is left out and a comment says so. A command of a
cron entry is written when the file that holds it is readable by every
user and it looks like no secret. A command of a sudo rule is written
unless it looks like a secret, whoever can read the file. Nothing reads
the document back yet; it does not change a server.

The content of a small text file that holds no secret is part of the
document, as a block. A file that may hold a secret, is binary, or is
larger than --inline-limit (16384 bytes by default) is written without
its content, with a comment that gives the reason. With --out-dir the
content of each file is written below DIR/files and named by the
resource as its source, and the document is DIR/NAME.yaml.

It is YAML by default; -o json gives the same data as JSON, which has
no comments. With --out the document goes to FILE, replacing it
atomically, readable by its owner alone, and nothing else is printed.
--out-dir does the same for a folder, which is made readable by its
owner alone, as are its files.

With --all it exports every object with every field, as the store holds
it, as a StateList: the observed record, with the conditions of each
object in its status.`,
		Example: `  lemano state pull web-07 > web-07.yaml
  lemano state pull web-07 --out-dir declarations/web-07
  lemano state pull web-07 --all --out state/web-07-all.yaml
  lemano state pull web-07 -g 3 -o json | jq '.spec.resources | length'`,
		Args: exactArgs("NAME"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if output == outputTable {
				output = outputYAML
			}
			if err := checkOutput(output); err != nil {
				return err
			}
			if outFile != "" && outDir != "" {
				return usagef("--out and --out-dir are exclusive: one writes a document, the other a folder")
			}
			if all && (outDir != "" || cmd.Flags().Changed("inline-limit")) {
				return usagef("--all exports the observed record, which has no file content: --out-dir and --inline-limit do not apply")
			}
			if inlineLimit < 0 {
				return usagef("--inline-limit cannot be negative")
			}
			var gen *int64
			if cmd.Flags().Changed("generation") {
				if generation < 0 {
					return usagef("%d is not a generation number (0, 1, 2, ...)", generation)
				}
				gen = &generation
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			var buf bytes.Buffer
			var files map[string][]byte
			var document string
			if all {
				state, err := c.GetState(cmd.Context(), v1alpha1.StateRequest{Name: args[0], Generation: gen})
				if err != nil {
					return err
				}
				if err := printObject(&buf, output, state); err != nil {
					return err
				}
			} else {
				d, err := c.GetDeclaration(cmd.Context(), v1alpha1.DeclarationRequest{
					Name: args[0], Generation: gen, Files: outDir != "", InlineLimit: inlineLimit})
				if err != nil {
					return err
				}
				if output == outputYAML {
					y, err := declarationYAML(d)
					if err != nil {
						return err
					}
					buf.Write(y)
				} else if err := encode.Unversioned(&buf, output, d); err != nil {
					return err
				}
				files = d.Files
				document = d.Metadata.Name
			}
			switch {
			case outDir != "":
				if document == "" || strings.ContainsAny(document, "/\\") {
					return usagef("the target name %q cannot name a file", document)
				}
				return writeDeclarationDir(outDir, document+"."+output, buf.Bytes(), files)
			case outFile != "":
				return writePrivateFileAtomic(outFile, buf.Bytes())
			}
			_, err = cmd.OutOrStdout().Write(buf.Bytes())
			return err
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "export every object with every field, as the store holds it, not the declaration")
	cmd.Flags().Int64VarP(&generation, "generation", "g", -1, "the generation to export (default: the latest)")
	cmd.Flags().StringVarP(&output, "output", "o", outputTable, "output format: yaml or json (default: yaml)")
	cmd.Flags().StringVar(&outFile, "out", "", "write the document to this file, replacing it atomically, readable by its owner alone")
	cmd.Flags().StringVar(&outDir, "out-dir", "", "write the document and the content of its files to this folder, readable by its owner alone")
	cmd.Flags().Int64Var(&inlineLimit, "inline-limit", v1alpha1.DefaultInlineLimit, "the largest file content written, in bytes")
	return cmd
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) diffCommand() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "diff NAME SEQ_A SEQ_B",
		Short: "Show what changed between two generations of a target",
		Long: `Show what changed between two generations of a target: the facts that
differ, and the objects added (+), removed (-) or changed (~). Under each
changed object, one line per field that changed, its path dotted:

  ~ status.schedule: "0 * * * *" -> "5 * * * *"
  + status.env.MAILTO: "root"

A field the kind declares sensitive (a command line, which can hold a
password) shows as "(sensitive value)": neither its old nor its new value
is printed, nor the keyed hash that stands in its place. A fact that Lemano
keeps sealed (the sshd settings that hold a command, such as ForceCommand)
is shown the same way, and with -o json as "sensitive": true with no old or
new value. With -o json, each changed object lists its fields under
objects.fields, as {path, op, from, to}, the path a JSON Pointer
("/status/schedule") and op one of add, remove, replace; a sensitive field
has "sensitive": true and no from or to.

A kind that one of the two generations did not read, because it needs root
and the target runs without, or because the host cannot have it, holds no
objects there. It is named under "Kinds not compared", and its objects are
not listed as added or removed.`,
		Example: `  lemano diff web-07 0 1`,
		Args:    exactArgs("NAME", "SEQ_A", "SEQ_B"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			from, err := parseSeq(args[1])
			if err != nil {
				return err
			}
			to, err := parseSeq(args[2])
			if err != nil {
				return err
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			d, err := c.Diff(cmd.Context(), v1alpha1.DiffRequest{Name: args[0], From: from, To: to})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if output != outputTable {
				return printObject(out, output, d)
			}
			return printDiff(cmd, d)
		},
	}
	addOutputFlag(cmd, &output)
	return cmd
}

func parseSeq(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0, usagef("%q is not a generation number (0, 1, 2, ...)", s)
	}
	return n, nil
}

func printDiff(cmd *cobra.Command, d *v1alpha1.Diff) error {
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "%s: generation %d -> %d\n", d.Target, d.From, d.To)
	if d.FromTargetUID != d.ToTargetUID {
		_, _ = fmt.Fprintf(out, "\nThe generations belong to different lives of the target (a new machine identity was confirmed in between):\n  targetUid %s -> %s\n",
			d.FromTargetUID, d.ToTargetUID)
	}
	if len(d.Facts) == 0 {
		_, _ = fmt.Fprintln(out, "\nFacts: no change")
	} else {
		_, _ = fmt.Fprintln(out, "\nFacts:")
		for _, f := range d.Facts {
			switch {
			case f.Sensitive:
				// The values are withheld, so the operation says what
				// happened to the fact.
				sign := map[string]string{v1alpha1.FieldAdd: "+", v1alpha1.FieldRemove: "-"}[f.Op]
				if sign == "" {
					sign = "~"
				}
				_, _ = fmt.Fprintf(out, "  %s %s: %s\n", sign, f.Name, sensitiveText)
			case len(f.Old) == 0:
				_, _ = fmt.Fprintf(out, "  + %s: %s\n", f.Name, jsonText(f.New))
			case len(f.New) == 0:
				_, _ = fmt.Fprintf(out, "  - %s: %s\n", f.Name, jsonText(f.Old))
			default:
				_, _ = fmt.Fprintf(out, "  ~ %s: %s -> %s\n", f.Name, jsonText(f.Old), jsonText(f.New))
			}
		}
	}
	if len(d.Kinds) > 0 {
		// A kind that one generation did not read holds no objects there:
		// its objects are not compared, so they never show as added or
		// removed without a change on the host.
		_, _ = fmt.Fprintln(out, "\nKinds not compared:")
		for _, k := range d.Kinds {
			_, _ = fmt.Fprintf(out, "  %s: %s in generation %d, %s in generation %d\n",
				k.Kind, v1alpha1.KindStateText(k.From), d.From, v1alpha1.KindStateText(k.To), d.To)
		}
	}
	o := d.Objects
	if len(o.Added)+len(o.Removed)+len(o.Changed) == 0 {
		_, err := fmt.Fprintln(out, "\nObjects: no change")
		return err
	}
	_, _ = fmt.Fprintln(out, "\nObjects:")
	for _, id := range o.Added {
		_, _ = fmt.Fprintf(out, "  + %s\n", id)
	}
	for _, id := range o.Removed {
		_, _ = fmt.Fprintf(out, "  - %s\n", id)
	}
	for _, id := range o.Changed {
		_, _ = fmt.Fprintf(out, "  ~ %s\n", id)
		printFields(out, "      ", o.Fields[id])
	}
	return nil
}

// printFields writes one line per changed field, its path dotted:
// "~ status.port: "22" -> "2222"", "+ status.env.MAILTO: "root"". A
// sensitive field shows as "(sensitive value)", never with a value.
func printFields(out io.Writer, indent string, fields []v1alpha1.FieldChange) {
	for _, f := range fields {
		sign, from, to := "~", jsonText(f.From), jsonText(f.To)
		if f.Sensitive {
			from, to = sensitiveText, sensitiveText
		}
		var value string
		switch f.Op {
		case v1alpha1.FieldAdd:
			sign, value = "+", to
		case v1alpha1.FieldRemove:
			sign, value = "-", from
		default:
			value = from + " -> " + to
			if f.Sensitive {
				value = sensitiveText
			}
		}
		_, _ = fmt.Fprintf(out, "%s%s %s: %s\n", indent, sign, dottedPath(f.Path), value)
	}
}

// sensitiveText stands for the value of a sensitive field.
const sensitiveText = "(sensitive value)"

// dottedPath writes a JSON Pointer with dots: "/status/env/MAILTO" is
// "status.env.MAILTO". A part that holds a dot or a space, or is empty, is
// quoted so the path stays readable.
func dottedPath(p string) string {
	if p == "" {
		return "(record)"
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, s := range parts {
		s = strings.ReplaceAll(strings.ReplaceAll(s, "~1", "/"), "~0", "~")
		if s == "" || strings.ContainsAny(s, ". \t\"") {
			s = strconv.Quote(s)
		}
		parts[i] = s
	}
	return strings.Join(parts, ".")
}

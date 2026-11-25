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
	var (
		output      string
		baseline    bool
		noContent   bool
		showSecrets bool
	)
	cmd := &cobra.Command{
		Use:   "diff NAME SEQ_A SEQ_B | diff NAME --baseline [SEQ]",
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
not listed as added or removed. In the same way, a file or directory that a
kind could not read in the newer generation, for lack of privilege, is
named under "Not read": the objects read from it before are kept unchanged
and listed there, not as removed. A file that could be listed but not read
keeps the content fields it had, named under "Content not read": its mode,
owner and size are compared as usual, its content is not. What the
target's first full package check found between the two (package files
that already differed from their package, or were gone) is named under
"First package check": the starting point, not changes, for as long as
those files stay as found (objects.firstPackageCheck in JSON).

When a kind was read with another version in one of the two generations, its
records are written again, and each differs in the version alone. That is not
a change of each object: the kind is named once under "Kinds updated"
("Package: kind updated 1.0.0 -> 1.1.0, 181 objects, no content change"), and
only an object whose content changed as well is listed as changed. With -o
json they are counted under objects.kindUpdated.

When a file's content changed, the text shows what changed in it, as
diff -u does: the lines removed (-) and added (+) with a few lines of
context, from the copies of the content the store keeps encrypted, decrypted
in memory for the command and never written down:

  ~ content changed
      --- /etc/hosts (generation 0)
      +++ /etc/hosts (generation 1)
      @@ -1,3 +1,3 @@
       127.0.0.1 localhost
      -::1 localhost
      +::1 localhost ip6-localhost

The content is shown only when it is safe: the file is readable by every
user (its mode has the "other read" bit) in both generations, the target's
contentExcludePaths do not name it, it is text, and it is not a file whose
text Lemano keeps sealed elsewhere (a crontab, a sudoers file, /etc/fstab,
sshd's configuration, an authorized_keys file), and its name or content
does not look like it holds secrets (a .env file, a private key, an
assigned password or token). Otherwise the line says why, for example
"~ content changed (not shown: the file may hold secrets, it is not
world-readable)" or "(not shown: it looks like it holds secrets: private
key)". A diff of more than 200 lines is cut and says how many lines it
left out. --show-secrets also shows files that only some users can read,
files of sealed text and files that look like they hold secrets, which
can hold passwords and keys; it never shows an
excluded or binary file, or content that was not stored. --no-content
shows no content, only "~ content changed", in every format. -o json and
-o yaml give the same diffs under objects.content, as {unified, added,
removed, omittedLines} or {reason}, with the same rules and the same cut
at 200 lines; --show-secrets adds the files that are not safe to show.
Keep the output out of the logs of CI jobs and tools. Control characters
in the lines shown by the text are written as escapes.

With --baseline, the target's baseline (see lemano baseline) is compared
with generation SEQ, or with the latest generation: each object is in
sync, changed, added (not in the baseline) or missing (in the baseline, no
longer seen). The text counts the objects in sync and lists the others;
-o json gives the state of every object under states.

Under "Attribution", each object changed has one line saying who changed
it, from what the host's logs recorded between the two passes: a package
operation ("installed by alice (apt-get)"), a sudo command or an audited
system call that names it ("changed by alice (sudo) at 12:05:00"), or
nothing ("no record of who changed it"). A sudo command is shown below its
line as the host logged it, unless it looks like it holds a secret, when it
is left out; -o json carries it as commandLine, or names it under sensitive.
A firewall rule is attributed to a sudo command that runs a firewall tool.`,
		Example: `  lemano diff web-07 0 1
  lemano diff web-07 --baseline
  lemano diff web-07 0 1 --no-content
  lemano diff web-07 0 1 --show-secrets
  lemano diff web-07 --baseline 5 -o json`,
		Args: func(cmd *cobra.Command, args []string) error {
			if baseline {
				return rangeArgs("NAME", "SEQ")(cmd, args)
			}
			return exactArgs("NAME", "SEQ_A", "SEQ_B")(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			content, err := contentMode(noContent, showSecrets)
			if err != nil {
				return err
			}
			req := v1alpha1.DiffRequest{Name: args[0], Baseline: baseline, To: -1, Content: content}
			if baseline {
				if len(args) == 2 {
					if req.To, err = parseSeq(args[1]); err != nil {
						return err
					}
				}
			} else {
				if req.From, err = parseSeq(args[1]); err != nil {
					return err
				}
				if req.To, err = parseSeq(args[2]); err != nil {
					return err
				}
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			d, err := c.Diff(cmd.Context(), req)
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
	cmd.Flags().BoolVar(&baseline, "baseline", false, "compare the target's baseline with generation SEQ, or with the latest")
	cmd.Flags().BoolVar(&noContent, "no-content", false, "do not show what changed in files, only that their content changed")
	cmd.Flags().BoolVar(&showSecrets, "show-secrets", false, "also show the content of files that only some users can read or that look like they hold secrets")
	addOutputFlag(cmd, &output)
	return cmd
}

// contentMode says which file content changes the diff asks the engine
// for. Every format shows what is safe by default; --no-content shows
// none, --show-secrets also what is not safe.
func contentMode(noContent, showSecrets bool) (v1alpha1.ContentMode, error) {
	if noContent && showSecrets {
		return v1alpha1.ContentNone, usagef("--no-content cannot be combined with --show-secrets")
	}
	switch {
	case showSecrets:
		return v1alpha1.ContentAll, nil
	case noContent:
		return v1alpha1.ContentNone, nil
	}
	return v1alpha1.ContentSafe, nil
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
	st := styleOf(out)
	if d.Baseline != nil {
		_, _ = fmt.Fprintf(out, "%s: baseline (generation %d) -> generation %d\n", d.Target, d.From, d.To)
		printAccepted(out, d.Baseline.Accepted)
	} else {
		_, _ = fmt.Fprintf(out, "%s: generation %d -> %d\n", d.Target, d.From, d.To)
	}
	if d.FromTargetUID != d.ToTargetUID {
		_, _ = fmt.Fprintf(out, "\nThe generations belong to different lives of the target (a new machine identity was confirmed in between):\n  targetUid %s -> %s\n",
			d.FromTargetUID, d.ToTargetUID)
	}
	if len(d.Facts) == 0 {
		_, _ = fmt.Fprintln(out, "\nFacts: no change")
	} else {
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("Facts:"))
		for _, f := range d.Facts {
			switch {
			case f.Sensitive:
				// The values are withheld, so the operation says what
				// happened to the fact.
				sign := map[string]string{v1alpha1.FieldAdd: "+", v1alpha1.FieldRemove: "-"}[f.Op]
				if sign == "" {
					sign = "~"
				}
				_, _ = fmt.Fprintln(out, st.Marker(sign, fmt.Sprintf("  %s %s: %s", sign, f.Name, sensitiveText)))
			case len(f.Old) == 0:
				_, _ = fmt.Fprintln(out, st.Green(fmt.Sprintf("  + %s: %s", f.Name, jsonText(f.New))))
			case len(f.New) == 0:
				_, _ = fmt.Fprintln(out, st.Red(fmt.Sprintf("  - %s: %s", f.Name, jsonText(f.Old))))
			default:
				_, _ = fmt.Fprintln(out, st.Yellow(fmt.Sprintf("  ~ %s: %s -> %s", f.Name, jsonText(f.Old), jsonText(f.New))))
			}
		}
	}
	if len(d.Kinds) > 0 {
		// A kind that one generation did not read holds no objects there:
		// its objects are not compared, so they never show as added or
		// removed without a change on the host.
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("Kinds not compared:"))
		for _, k := range d.Kinds {
			_, _ = fmt.Fprintf(out, "  %s: %s in generation %d, %s in generation %d\n",
				k.Kind, v1alpha1.KindStateText(k.From), d.From, v1alpha1.KindStateText(k.To), d.To)
		}
	}
	if f := d.Objects.FirstPackageCheck; f != nil {
		// What the first full package check found was there before it
		// could be checked: the starting point, not changes.
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("First package check (the starting point, not changes):"))
		_, _ = fmt.Fprintf(out, "  %s\n", v1alpha1.FirstPackageCheckText(f))
	}
	printDiffNotRead(out, d)
	if len(d.Objects.KindUpdated) > 0 {
		// A new version of a kind writes its records again. That is the
		// kind's change, said once, not a change of each object.
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("Kinds updated:"))
		for _, u := range d.Objects.KindUpdated {
			_, _ = fmt.Fprintf(out, "  %s\n", v1alpha1.KindUpdateText(u))
		}
	}
	o := d.Objects
	// Against a baseline, objects are named by their state: in sync,
	// changed, added or missing.
	added, removed, changed := "", "", ""
	if d.Baseline != nil {
		inSync := 0
		for _, s := range d.States {
			if s == v1alpha1.ObjectInSync {
				inSync++
			}
		}
		_, _ = fmt.Fprintf(out, "\n%s %d in sync, %d changed, %d added, %d missing\n", st.Bold("Objects against the baseline:"),
			inSync, len(o.Changed), len(o.Added), len(o.Removed))
		added, removed, changed = " (added)", " (missing)", " (changed)"
	} else if len(o.Added)+len(o.Removed)+len(o.Changed) == 0 {
		_, err := fmt.Fprintln(out, "\n"+st.Bold("Objects:")+" no change")
		return err
	} else {
		_, _ = fmt.Fprintln(out, "\n"+st.Bold("Objects:"))
	}
	for _, id := range o.Added {
		_, _ = fmt.Fprintln(out, st.Green(fmt.Sprintf("  + %s%s", escapeControl(id), added)))
	}
	for _, id := range o.Removed {
		_, _ = fmt.Fprintln(out, st.Red(fmt.Sprintf("  - %s%s", escapeControl(id), removed)))
	}
	for _, id := range o.Changed {
		_, _ = fmt.Fprintln(out, st.Yellow(fmt.Sprintf("  ~ %s%s", escapeControl(id), changed)))
		printChangedObject(out, d, id)
	}
	printAttribution(out, d.Attribution, o)
	return nil
}

// printFields writes one line per changed field, its path dotted:
// "~ status.port: "22" -> "2222"", "+ status.env.MAILTO: "root"". A
// sensitive field shows as "(sensitive value)", never with a value.
func printFields(out io.Writer, indent string, fields []v1alpha1.FieldChange) {
	st := styleOf(out)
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
		_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Marker(sign, sign+" "+dottedPath(f.Path)+": "+value))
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
		parts[i] = escapeControl(s)
	}
	return strings.Join(parts, ".")
}

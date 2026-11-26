// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

func (a *app) stateShowCommand() *cobra.Command {
	var (
		output     string
		generation int64
	)
	cmd := &cobra.Command{
		Use:   "show NAME ADDRESS [-g N] [-o json|yaml]",
		Short: "Show the attributes of one object of a target",
		Long: `Show one object of a generation of a target (the latest, or the one -g
names): its recorded attributes, sorted, as the blocks of a plan are
written. ADDRESS is the object as lemano diff prints it: KIND/IDENTITY.

Sensitive fields show as (sensitive value). The content of a file is
never printed: its hash is among the attributes, and a line says why a
diff would not show it either. When the target has a baseline, "~" marks
each field that differs from the accepted state and "+" marks an object
the baseline does not have. The conditions and notes the object's kind
declares follow the block.

With -o, the object is printed as stored, with its status, as a KRM
object; sensitive fields hold keyed hashes, never their values.`,
		Example: `  lemano state show web-07 Package/nginx
  lemano state show web-07 File//etc/nginx/nginx.conf -g 3
  lemano state show web-07 Sysctl/vm.swappiness -o yaml`,
		Args: exactArgs("NAME", "ADDRESS"),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			req := v1alpha1.ObjectRequest{Name: args[0], Address: args[1]}
			if cmd.Flags().Changed("generation") {
				if generation < 0 {
					return usagef("%d is not a generation number (0, 1, 2, ...)", generation)
				}
				req.Generation = &generation
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			d, err := c.GetObject(cmd.Context(), req)
			if err != nil {
				return err
			}
			if output != outputTable {
				return printObject(cmd.OutOrStdout(), output, d.Item)
			}
			return writeObjectBlock(cmd.OutOrStdout(), d)
		},
	}
	cmd.Flags().Int64VarP(&generation, "generation", "g", -1, "the generation to show (default: the latest)")
	addOutputFlag(cmd, &output)
	return cmd
}

// writeObjectBlock writes an object as a block of sorted attributes.
func writeObjectBlock(w io.Writer, d *v1alpha1.ObjectDetail) error {
	it := d.Item
	r := &blockWriter{marks: blockMarks(d)}
	gen := ""
	if it.Generation != nil {
		gen = fmt.Sprintf(": generation %d of %s", *it.Generation, it.Target)
	}
	fmt.Fprintf(&r.b, "# %s/%s%s\n", escapeControl(it.Kind), escapeControl(it.ID), gen)
	if bl := d.Baseline; bl != nil {
		state := v1alpha1.ObjectStateText(bl.State)
		if bl.State == v1alpha1.ObjectAdded {
			state = "not in the baseline"
		}
		fmt.Fprintf(&r.b, "# baseline (generation %d): %s\n", bl.Generation, state)
	}
	open := it.Kind + " " + strconv.Quote(it.ID) + " {"
	if len(it.Status) == 0 {
		open += "}"
	}
	r.line(r.marks.of(statusPath), 0, open)
	if len(it.Status) > 0 {
		r.members(statusPath, 1, it.Status)
		r.line(r.marks.of(statusPath), 0, "}")
	}
	for _, c := range it.Conditions {
		if c.Status == v1alpha1.ConditionTrue {
			fmt.Fprintf(&r.b, "# condition: %s\n", c.Type)
		} else {
			fmt.Fprintf(&r.b, "# cannot judge %s: %s: %s\n", c.Type, escapeControl(c.Reason), escapeControl(c.Message))
		}
	}
	for _, n := range it.Notes {
		fmt.Fprintf(&r.b, "# note: %s\n", escapeControl(n))
	}
	for _, p := range it.Problems {
		fmt.Fprintf(&r.b, "# cannot compute a note: %s\n", escapeControl(p))
	}
	if bl := d.Baseline; bl != nil {
		for _, f := range bl.Fields {
			if f.Op == v1alpha1.FieldRemove {
				fmt.Fprintf(&r.b, "# in the baseline, not now: %s\n", escapeControl(f.Path))
			}
		}
	}
	if c := d.Content; c != nil {
		if c.Reason == "" {
			r.b.WriteString("# content: not printed here; lemano diff shows how it changed\n")
		} else {
			fmt.Fprintf(&r.b, "# content: not shown: %s\n", v1alpha1.ContentNotShownText(c.Reason, c.SecretRule))
		}
	}
	_, err := io.WriteString(w, r.b.String())
	return err
}

// statusPath is where an object's attributes are in its record.
const statusPath = "/status"

// markSet says which lines of a block carry a mark.
type markSet struct {
	// added marks every line: the baseline does not have the object.
	added bool
	// changed holds the paths of the fields that differ, and of every
	// container that holds one.
	changed map[string]bool
	// sensitive holds the paths of the fields not to show.
	sensitive map[string]bool
}

// blockMarks derives the marks of an object's block.
func blockMarks(d *v1alpha1.ObjectDetail) markSet {
	m := markSet{changed: map[string]bool{}, sensitive: map[string]bool{}}
	for _, p := range d.Sensitive {
		m.sensitive[p] = true
	}
	bl := d.Baseline
	if bl == nil {
		return m
	}
	m.added = bl.State == v1alpha1.ObjectAdded
	for _, f := range bl.Fields {
		if f.Op == v1alpha1.FieldRemove {
			continue
		}
		for p := f.Path; p != ""; p = p[:strings.LastIndex(p, "/")] {
			m.changed[p] = true
		}
	}
	return m
}

// of returns the mark of the line of the field at path: two columns.
func (m markSet) of(path string) string {
	switch {
	case m.added:
		return "+ "
	case m.changed[path]:
		return "~ "
	}
	return "  "
}

// blockWriter writes the lines of a block.
type blockWriter struct {
	b     strings.Builder
	marks markSet
}

func (r *blockWriter) line(mark string, indent int, text string) {
	r.b.WriteString(mark)
	r.b.WriteString(strings.Repeat("    ", indent))
	r.b.WriteString(text)
	r.b.WriteByte('\n')
}

var bareKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// members writes the entries of a map, sorted, with the equal signs
// aligned.
func (r *blockWriter) members(path string, indent int, m map[string]any) {
	names := slices.Sorted(maps.Keys(m))
	labels := make([]string, len(names))
	width := 0
	for i, n := range names {
		labels[i] = n
		if !bareKey.MatchString(n) {
			labels[i] = strconv.Quote(n)
		}
		width = max(width, len(labels[i]))
	}
	for i, n := range names {
		r.value(path+"/"+escapePointer(n), indent, fmt.Sprintf("%-*s = ", width, labels[i]), "", m[n])
	}
}

// value writes one value: a scalar on a line, a map or a list as a
// bracketed group. prefix is "key = " or empty for a list element; tail
// is the comma after a list element.
func (r *blockWriter) value(path string, indent int, prefix, tail string, v any) {
	mark := r.marks.of(path)
	if r.marks.sensitive[path] {
		r.line(mark, indent, prefix+sensitiveText+tail)
		return
	}
	switch x := v.(type) {
	case map[string]any:
		if len(x) == 0 {
			r.line(mark, indent, prefix+"{}"+tail)
			return
		}
		r.line(mark, indent, prefix+"{")
		r.members(path, indent+1, x)
		r.line(mark, indent, "}"+tail)
	case []any:
		if len(x) == 0 {
			r.line(mark, indent, prefix+"[]"+tail)
			return
		}
		r.line(mark, indent, prefix+"[")
		for i, e := range x {
			r.value(path+"/"+strconv.Itoa(i), indent+1, "", ",", e)
		}
		r.line(mark, indent, "]"+tail)
	default:
		r.line(mark, indent, prefix+scalarText(v)+tail)
	}
}

// scalarText writes a scalar as a person reads it: strings quoted.
func scalarText(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return strconv.Quote(x)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(v)
}

// escapePointer writes a path part as RFC 6901 does.
func escapePointer(s string) string {
	return strings.NewReplacer("~", "~0", "/", "~1").Replace(s)
}

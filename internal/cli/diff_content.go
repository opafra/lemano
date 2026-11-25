// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/cli/style"
)

// contentField reports whether path is one of the fields of a File record
// that stand for its content: the keyed hashes and the reference to the
// encrypted copy. The text says "content changed" in their place.
func contentField(path string) bool {
	switch path {
	case "/status/sha256Mac", "/status/contentHash", "/status/content":
		return true
	}
	return strings.HasPrefix(path, "/status/content/")
}

// printChangedObject writes what changed in one object: a line per field,
// and, for a file whose content changed, one line for the content in
// place of the keyed hashes that stand for it, followed by the lines that
// changed when the diff carries them.
func printChangedObject(out io.Writer, d *v1alpha1.Diff, id string) {
	const indent = "      "
	st := styleOf(out)
	fields := d.Objects.Fields[id]
	path, isFile := strings.CutPrefix(id, "File/")
	contentChanged := false
	if isFile {
		for _, f := range fields {
			if f.Path == "/status/sha256Mac" && f.Op == v1alpha1.FieldReplace {
				contentChanged = true
			}
		}
	}
	if !contentChanged {
		printFields(out, indent, fields)
		return
	}
	rest := make([]v1alpha1.FieldChange, 0, len(fields))
	for _, f := range fields {
		if !contentField(f.Path) {
			rest = append(rest, f)
		}
	}
	printFields(out, indent, rest)
	c, carried := d.Objects.Content[id]
	switch {
	case !carried:
		_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Yellow("~ content changed"))
	case c.Reason != "":
		_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Yellow("~ content changed (not shown: "+v1alpha1.ContentNotShownText(c.Reason, c.SecretRule)+")"))
	default:
		_, _ = fmt.Fprintf(out, "%s%s\n", indent, st.Yellow("~ content changed"))
		in := indent + "  "
		name := escapeControl(path)
		_, _ = fmt.Fprintf(out, "%s%s\n%s%s\n", in, st.Bold(fmt.Sprintf("--- %s (generation %d)", name, d.From)), in, st.Bold(fmt.Sprintf("+++ %s (generation %d)", name, d.To)))
		for line := range strings.SplitSeq(strings.TrimSuffix(c.Unified, "\n"), "\n") {
			_, _ = fmt.Fprintf(out, "%s%s\n", in, unifiedLine(st, escapeControl(line)))
		}
		if c.OmittedLines > 0 {
			_, _ = fmt.Fprintf(out, "%s... %d more lines not shown (%d added, %d removed in all)\n",
				in, c.OmittedLines, c.Added, c.Removed)
		}
	}
}

// escapeControl writes the control characters of s, except the tab, as
// escapes (\r, \x1b, \u0085), so that a file's content cannot move the
// cursor, change colours or fake output on the terminal that shows it.
func escapeControl(s string) string {
	if !strings.ContainsFunc(s, isControl) {
		return s
	}
	var sb strings.Builder
	for _, r := range s {
		switch {
		case r == '\r':
			sb.WriteString(`\r`)
		case !isControl(r):
			sb.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&sb, `\x%02x`, r)
		default:
			fmt.Fprintf(&sb, `\u%04x`, r)
		}
	}
	return sb.String()
}

// isControl reports whether r is a control character other than the tab:
// the C0 and C1 controls and DEL, and the Unicode line and bidirectional
// controls that can reorder or split text.
func isControl(r rune) bool {
	switch {
	case r == '\t':
		return false
	case r < 0x20, r >= 0x7f && r <= 0x9f:
		return true
	case r == 0x2028, r == 0x2029, r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069:
		return true
	}
	return false
}

// unifiedLine colours a line of a unified diff by its first character:
// added green, removed red, a hunk header dim.
func unifiedLine(st style.Style, line string) string {
	switch {
	case strings.HasPrefix(line, "+"):
		return st.Green(line)
	case strings.HasPrefix(line, "-"):
		return st.Red(line)
	case strings.HasPrefix(line, "@@"):
		return st.Dim(line)
	}
	return line
}

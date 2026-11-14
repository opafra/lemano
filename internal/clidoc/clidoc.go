// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package clidoc writes the reference pages of a command line: one
// Markdown page per command, from the command tree itself, so that the
// pages cannot drift from the help.
package clidoc

import (
	"bytes"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// IndexPage is the name of the page that lists every command.
const IndexPage = "index.md"

// exitCodesLink is where a page sends the reader for the exit codes,
// relative to the folder of the pages.
const exitCodesLink = "../lemano/exit-codes.md"

// Pages returns the page of every visible command under the roots and
// of the commands below them, by file name, and the index page. A hidden
// command and its subcommands, and the generated help command, have no
// page.
func Pages(roots ...*cobra.Command) map[string][]byte {
	var all []*cobra.Command
	for _, r := range roots {
		collect(r, &all)
	}
	pages := map[string][]byte{}
	for _, c := range all {
		pages[FileName(c)] = page(c)
	}
	pages[IndexPage] = index(all)
	return pages
}

// FileName is the name of a command's page: its path with underscores,
// so that "lemano target rekey" is lemano_target_rekey.md.
func FileName(c *cobra.Command) string {
	return strings.ReplaceAll(c.CommandPath(), " ", "_") + ".md"
}

func collect(c *cobra.Command, out *[]*cobra.Command) {
	if c.Hidden || c.Name() == "help" {
		return
	}
	*out = append(*out, c)
	subs := append([]*cobra.Command(nil), c.Commands()...)
	sort.Slice(subs, func(i, j int) bool { return subs[i].Name() < subs[j].Name() })
	for _, s := range subs {
		collect(s, out)
	}
}

func page(c *cobra.Command) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "# %s\n\n", c.CommandPath())
	if c.Short != "" {
		fmt.Fprintf(&b, "%s\n\n", c.Short)
	}
	if long := strings.TrimSpace(c.Long); long != "" {
		fmt.Fprintf(&b, "## Description\n\n%s\n\n", fenced("text", long))
	}
	fmt.Fprintf(&b, "## Synopsis\n\n%s\n\n", fenced("", usageLine(c)))
	if ex := strings.TrimRight(trimIndent(c.Example), "\n"); ex != "" {
		fmt.Fprintf(&b, "## Examples\n\n%s\n\n", fenced("sh", ex))
	}
	if t := flagTable(c.NonInheritedFlags()); t != "" {
		fmt.Fprintf(&b, "## Flags\n\n%s\n", t)
	}
	if t := flagTable(c.InheritedFlags()); t != "" {
		fmt.Fprintf(&b, "## Flags inherited from parent commands\n\n%s\n", t)
	}
	fmt.Fprintf(&b, "## Exit codes\n\nSee [exit codes](%s).\n\n", exitCodesLink)
	var see []string
	if p := c.Parent(); p != nil && !p.Hidden {
		see = append(see, fmt.Sprintf("- [%s](%s): the parent command", p.CommandPath(), FileName(p)))
	}
	for _, s := range visibleSubs(c) {
		see = append(see, fmt.Sprintf("- [%s](%s): %s", s.CommandPath(), FileName(s), s.Short))
	}
	if len(see) > 0 {
		fmt.Fprintf(&b, "## See also\n\n%s\n", strings.Join(see, "\n"))
	}
	return append(bytes.TrimRight(b.Bytes(), "\n"), '\n')
}

func index(all []*cobra.Command) []byte {
	var b bytes.Buffer
	b.WriteString("# Command reference\n\nOne page per command. They are written from the commands' own help (`make docs`).\n\n")
	b.WriteString("| Command | Description |\n|---|---|\n")
	for _, c := range all {
		fmt.Fprintf(&b, "| [%s](%s) | %s |\n", c.CommandPath(), FileName(c), escapeCell(c.Short))
	}
	return append(bytes.TrimRight(b.Bytes(), "\n"), '\n')
}

func visibleSubs(c *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	for _, s := range c.Commands() {
		if !s.Hidden && s.Name() != "help" {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// usageLine is the command's use line with its path in front.
func usageLine(c *cobra.Command) string {
	parent := path.Dir(strings.ReplaceAll(c.CommandPath(), " ", "/"))
	prefix := ""
	if parent != "." {
		prefix = strings.ReplaceAll(parent, "/", " ") + " "
	}
	return prefix + c.Use
}

// trimIndent removes the indentation the examples share.
func trimIndent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	indent := -1
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		n := len(l) - len(strings.TrimLeft(l, " "))
		if indent < 0 || n < indent {
			indent = n
		}
	}
	for i, l := range lines {
		if len(l) >= indent && indent > 0 {
			lines[i] = l[indent:]
		}
	}
	return strings.Join(lines, "\n")
}

// fenced puts text in a code block that no line of it can close.
func fenced(lang, text string) string {
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	return fence + lang + "\n" + text + "\n" + fence
}

func flagTable(fs *pflag.FlagSet) string {
	var rows []string
	fs.VisitAll(func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		name := "`--" + f.Name + "`"
		if f.Shorthand != "" {
			name = "`-" + f.Shorthand + "`, " + name
		}
		typ := f.Value.Type()
		if typ == "bool" {
			typ = ""
		}
		def := ""
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "[]" {
			def = "`" + f.DefValue + "`"
		}
		rows = append(rows, fmt.Sprintf("| %s | %s | %s | %s |", name, escapeCell(typ), escapeCell(def), escapeCell(f.Usage)))
	})
	if len(rows) == 0 {
		return ""
	}
	return "| Flag | Type | Default | Description |\n|---|---|---|---|\n" + strings.Join(rows, "\n") + "\n"
}

// escapeCell makes text fit one cell of a Markdown table.
func escapeCell(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	return strings.ReplaceAll(s, "\n", " ")
}

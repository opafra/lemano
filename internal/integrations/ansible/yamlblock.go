// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The two edits of this file change a value that is written on several
// lines: a block scalar (| or >) whose text is replaced, and a one-line
// value replaced by an Ansible Vault value. Like every edit of the editor,
// they touch only the bytes of the value.

// foldBreaks matches each run of line breaks of a text.
var foldBreaks = regexp.MustCompile(`\n+`)

// blockSplice replaces the text of a block scalar: the lines under its
// header. The header, its chomping indicator and its comment, the body's
// indentation and everything around the body stay as they were. The value
// takes the trailing line breaks the chomping indicator allows: none with
// -, one with no indicator, as many as given (one at least) with +.
func blockSplice(src []byte, lines []int, n *yaml.Node, value string) (splice, error) {
	if strings.ContainsFunc(value, func(r rune) bool { return r == '\r' || r < 0x20 && r != '\n' && r != '\t' }) {
		return splice{}, fmt.Errorf("%w: the new text holds control characters", errNotEditable)
	}
	if strings.TrimSpace(value) == "" || n.Value == "" {
		return splice{}, fmt.Errorf("%w: an empty block scalar", errNotEditable)
	}
	hoff, err := offset(src, lines, n.Line, n.Column)
	if err != nil {
		return splice{}, err
	}
	header := string(src[hoff:lineEnd(src, hoff)])
	if header == "" || header[0] != '|' && header[0] != '>' {
		return splice{}, fmt.Errorf("%w: the block scalar's header was not found", errNotEditable)
	}
	folded := header[0] == '>'
	chomp := byte(0)
	i := 1
	for ; i < len(header) && strings.IndexByte("+-0123456789", header[i]) >= 0; i++ {
		if header[i] >= '0' && header[i] <= '9' {
			return splice{}, fmt.Errorf("%w: a block scalar with an indentation indicator", errNotEditable)
		}
		chomp = header[i]
	}
	if rest := strings.TrimSpace(header[i:]); rest != "" && !strings.HasPrefix(rest, "#") {
		return splice{}, fmt.Errorf("%w: unexpected text after the block scalar's header", errNotEditable)
	}
	// The body: the lines indented as the first one is, up to the first
	// line that is less indented.
	lineText := func(l int) string {
		s := lines[l-1]
		return string(src[s:lineEnd(src, s)])
	}
	indent, last := -1, n.Line
	for l := n.Line + 1; l <= len(lines); l++ {
		text := lineText(l)
		if strings.TrimSpace(text) == "" {
			continue
		}
		ind := len(text) - len(strings.TrimLeft(text, " "))
		if indent < 0 {
			indent = ind
		}
		if ind < indent {
			break
		}
		last = l
	}
	if indent < 0 || last == n.Line {
		return splice{}, fmt.Errorf("%w: a block scalar with no body", errNotEditable)
	}
	end := lineEnd(src, lines[last-1])
	if end < len(src) {
		end++
	}
	if chomp == '+' {
		// The blank lines after the body are part of the value.
		for l := last + 1; l <= len(lines) && lines[l-1] < len(src); l++ {
			if strings.TrimSpace(lineText(l)) != "" {
				break
			}
			end = lineEnd(src, lines[l-1])
			if end < len(src) {
				end++
			}
		}
	}
	body := strings.TrimRight(value, "\n")
	tail := "\n"
	switch chomp {
	case '-':
		tail = ""
	case '+':
		if t := value[len(body):]; t != "" {
			tail = t
		}
	}
	want := body + tail
	if first, _, _ := strings.Cut(strings.TrimLeft(body, "\n"), "\n"); first != "" && (first[0] == ' ' || first[0] == '\t') {
		return splice{}, fmt.Errorf("%w: the new text starts with a space", errNotEditable)
	}
	if folded {
		// A folded scalar joins lines: a line break is kept by a blank line.
		for _, l := range strings.Split(body, "\n") {
			if l != "" && (l[0] == ' ' || l[0] == '\t') {
				return splice{}, fmt.Errorf("%w: a folded scalar cannot hold an indented line", errNotEditable)
			}
		}
		body = foldBreaks.ReplaceAllStringFunc(body, func(s string) string { return s + "\n" })
	}
	pad := strings.Repeat(" ", indent)
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimSuffix(body+tail, "\n"), "\n") {
		if l != "" {
			b.WriteString(pad)
			b.WriteString(l)
		}
		b.WriteString("\n")
	}
	text := b.String()
	if end > 0 && src[end-1] != '\n' {
		// The file ends in the body, with no line break: the value has none
		// either.
		text = strings.TrimSuffix(text, "\n")
		want = strings.TrimSuffix(want, "\n")
	}
	return splice{start: lines[n.Line], end: end, text: text, want: &want}, nil
}

// vaultSplice replaces a one-line value of a block mapping by an Ansible
// Vault value, written as !vault | with the encrypted text under it. A
// comment after the old value moves to the header line.
func vaultSplice(src []byte, lines []int, n, parent *yaml.Node, enc string) (splice, error) {
	if parent == nil || parent.Kind != yaml.MappingNode || parent.Style&yaml.FlowStyle != 0 || n.Kind != yaml.ScalarNode ||
		n.Tag == "!vault" || n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return splice{}, fmt.Errorf("%w: not a one-line value of a block mapping", errNotEditable)
	}
	if strings.TrimSpace(enc) == "" || strings.ContainsAny(enc, "\r") {
		return splice{}, fmt.Errorf("%w: no Vault text", errNotEditable)
	}
	sp, err := replaceSplice(src, lines, n, "x")
	if err != nil {
		return splice{}, err
	}
	eol := lineEnd(src, sp.start)
	rest := strings.TrimSpace(string(src[sp.end:eol]))
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return splice{}, fmt.Errorf("%w: the value is followed by more text", errNotEditable)
	}
	keyCol := -1
	for i := 1; i < len(parent.Content); i += 2 {
		if parent.Content[i] == n {
			keyCol = parent.Content[i-1].Column - 1
		}
	}
	if keyCol < 0 {
		return splice{}, fmt.Errorf("%w: the key of the value was not found", errNotEditable)
	}
	pad := strings.Repeat(" ", keyCol+2)
	var b strings.Builder
	b.WriteString("!vault |")
	if rest != "" {
		b.WriteString("  " + rest)
	}
	for _, l := range strings.Split(strings.TrimSuffix(enc, "\n"), "\n") {
		b.WriteString("\n" + pad + l)
	}
	want := strings.TrimSuffix(enc, "\n") + "\n"
	return splice{start: sp.start, end: eol, text: b.String(), want: &want}, nil
}

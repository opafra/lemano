// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// The editor changes a user's YAML file in place: it replaces only the
// bytes of the value it changes, removes only the lines of the item it
// removes, and adds text only after the last item of a list or mapping.
// It never writes a file back from its parsed form, so comments, quoting,
// indentation and key order stay as the user wrote them. Every edit is
// checked by parsing the result again: it must differ from the original
// by the intended changes alone.

// errNotEditable is returned when a value cannot be edited in place
// safely (a block scalar, a flow list, a value spread on several lines).
var errNotEditable = errors.New("not editable in place")

// yamlEditKind is what an edit does.
type yamlEditKind int

const (
	// editReplace replaces a scalar's value.
	editReplace yamlEditKind = iota
	// editVault replaces a one-line scalar by an Ansible Vault value,
	// given as the encrypted text.
	editVault
	// editDelete removes an item of a block list.
	editDelete
	// editAppend adds items to the end of a block list, or keys to the
	// end of a block mapping, given as YAML text at column 0.
	editAppend
)

// yamlEdit is one change of a YAML file, at a path from the document's
// root: a string steps into a mapping by key, an int into a list by
// index.
type yamlEdit struct {
	Kind  yamlEditKind
	Path  []any
	Value string // editReplace
	Text  string // editAppend
}

// splice is a change of bytes [start, end) of the original file.
type splice struct {
	start, end int
	text       string
	// want, when set, is the value the edited node holds once the text is
	// parsed again, if it is not the edit's own value: a block scalar
	// takes the trailing line breaks its chomping indicator allows.
	want *string
}

// applyYAMLEdits applies edits to src and returns the new file, or an
// error when an edit cannot be made in place or the result is not the
// original with the edits alone.
func applyYAMLEdits(src []byte, edits []yamlEdit) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return nil, fmt.Errorf("%w: not a single YAML document", errNotEditable)
	}
	root := doc.Content[0]
	lines := lineStarts(src)
	var sps []splice
	eff := slices.Clone(edits) // the edits as they read back
	for i, e := range edits {
		n, parent, err := nodeAt(root, e.Path)
		if err != nil {
			return nil, err
		}
		var sp splice
		switch e.Kind {
		case editReplace:
			sp, err = replaceSplice(src, lines, n, e.Value)
		case editVault:
			sp, err = vaultSplice(src, lines, n, parent, e.Value)
		case editDelete:
			sp, err = deleteSplice(src, lines, parent, n)
		case editAppend:
			sp, err = appendSplice(src, lines, n, e.Text)
		}
		if err != nil {
			return nil, err
		}
		if sp.want != nil {
			eff[i].Value = *sp.want
		}
		sps = append(sps, sp)
	}
	// From the end of the file: offsets before a splice still hold. Of two
	// additions at one place, the later one goes in first, so that they
	// end up in their order.
	slices.Reverse(sps)
	sort.SliceStable(sps, func(i, j int) bool { return sps[i].start > sps[j].start })
	for i := 1; i < len(sps); i++ {
		if sps[i].end > sps[i-1].start || sps[i].start == sps[i-1].start && sps[i].end != sps[i].start {
			return nil, fmt.Errorf("%w: two edits touch the same text", errNotEditable)
		}
	}
	out := slices.Clone(src)
	for _, sp := range sps {
		out = slices.Concat(out[:sp.start], []byte(sp.text), out[sp.end:])
	}
	if err := verifyYAMLEdits(root, out, eff); err != nil {
		return nil, err
	}
	return out, nil
}

// verifyYAMLEdits parses out and checks that it is the original with the
// edits applied, and nothing else.
func verifyYAMLEdits(orig *yaml.Node, out []byte, edits []yamlEdit) error {
	want := project(orig)
	// Deletions in a list are applied from the last index down, so that
	// the indexes of the others still hold.
	order := slices.Clone(edits)
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Kind != editDelete || order[j].Kind != editDelete {
			return order[i].Kind < order[j].Kind
		}
		return lastIndex(order[i].Path) > lastIndex(order[j].Path)
	})
	for _, e := range order {
		var err error
		if want, err = mutate(want, e); err != nil {
			return err
		}
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(out, &doc); err != nil {
		return fmt.Errorf("the edited file does not parse: %w", err)
	}
	if len(doc.Content) != 1 || !reflect.DeepEqual(project(doc.Content[0]), want) {
		return errors.New("the edited file differs from the original by more than the intended changes")
	}
	return nil
}

func lastIndex(p []any) int {
	if len(p) == 0 {
		return -1
	}
	i, _ := p[len(p)-1].(int)
	return i
}

// pair is a key and its value in a projected mapping.
type pair struct {
	K string
	V any
}

// project turns a node into plain values that compare by what they mean
// to a reader of the file: scalars by their text, mappings as ordered
// pairs, lists as lists. Styles and comments are left out.
func project(n *yaml.Node) any {
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Value
	case yaml.AliasNode:
		return "*" + n.Value
	case yaml.SequenceNode:
		out := []any{}
		for _, c := range n.Content {
			out = append(out, project(c))
		}
		return out
	case yaml.MappingNode:
		out := []pair{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			out = append(out, pair{n.Content[i].Value, project(n.Content[i+1])})
		}
		return out
	case yaml.DocumentNode:
		if len(n.Content) == 1 {
			return project(n.Content[0])
		}
	}
	return nil
}

// mutate applies one edit to a projected value.
func mutate(v any, e yamlEdit) (any, error) {
	if len(e.Path) == 0 {
		switch e.Kind {
		case editReplace, editVault:
			return e.Value, nil
		case editAppend:
			var doc yaml.Node
			if err := yaml.Unmarshal([]byte(e.Text), &doc); err != nil || len(doc.Content) != 1 {
				return nil, fmt.Errorf("the text to add does not parse: %w", err)
			}
			add := project(doc.Content[0])
			switch cur := v.(type) {
			case []any:
				items, ok := add.([]any)
				if !ok {
					return nil, errors.New("items to add to a list are not a list")
				}
				return append(slices.Clone(cur), items...), nil
			case []pair:
				keys, ok := add.([]pair)
				if !ok {
					return nil, errors.New("keys to add to a mapping are not a mapping")
				}
				return append(slices.Clone(cur), keys...), nil
			}
		}
		return nil, errors.New("bad edit")
	}
	switch step := e.Path[0].(type) {
	case string:
		m, ok := v.([]pair)
		if !ok {
			return nil, fmt.Errorf("no mapping at %v", step)
		}
		m = slices.Clone(m)
		for i := range m {
			if m[i].K == step {
				nv, err := mutate(m[i].V, yamlEdit{Kind: e.Kind, Path: e.Path[1:], Value: e.Value, Text: e.Text})
				if err != nil {
					return nil, err
				}
				m[i].V = nv
				return m, nil
			}
		}
		return nil, fmt.Errorf("no key %q", step)
	case int:
		l, ok := v.([]any)
		if !ok || step < 0 || step >= len(l) {
			return nil, fmt.Errorf("no item %d", step)
		}
		l = slices.Clone(l)
		if len(e.Path) == 1 && e.Kind == editDelete {
			return slices.Delete(l, step, step+1), nil
		}
		nv, err := mutate(l[step], yamlEdit{Kind: e.Kind, Path: e.Path[1:], Value: e.Value, Text: e.Text})
		if err != nil {
			return nil, err
		}
		l[step] = nv
		return l, nil
	}
	return nil, errors.New("bad path")
}

// nodeAt returns the node at path, and its parent.
func nodeAt(root *yaml.Node, path []any) (n, parent *yaml.Node, err error) {
	n = root
	for _, step := range path {
		parent = n
		switch s := step.(type) {
		case string:
			if n.Kind != yaml.MappingNode {
				return nil, nil, fmt.Errorf("no mapping for key %q", s)
			}
			var found *yaml.Node
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == s {
					found = n.Content[i+1]
				}
			}
			if found == nil {
				return nil, nil, fmt.Errorf("no key %q", s)
			}
			n = found
		case int:
			if n.Kind != yaml.SequenceNode || s < 0 || s >= len(n.Content) {
				return nil, nil, fmt.Errorf("no item %d", s)
			}
			n = n.Content[s]
		}
	}
	return n, parent, nil
}

func lineStarts(src []byte) []int {
	out := []int{0}
	for i, c := range src {
		if c == '\n' {
			out = append(out, i+1)
		}
	}
	return out
}

// offset returns the byte offset of a node's line and column (both from
// 1, the column counted in characters).
func offset(src []byte, lines []int, line, col int) (int, error) {
	if line < 1 || line > len(lines) {
		return 0, fmt.Errorf("%w: no line %d", errNotEditable, line)
	}
	off := lines[line-1]
	for c := 1; c < col; c++ {
		if off >= len(src) || src[off] == '\n' {
			return 0, fmt.Errorf("%w: no column %d on line %d", errNotEditable, col, line)
		}
		_, size := utf8.DecodeRune(src[off:])
		off += size
	}
	return off, nil
}

func lineEnd(src []byte, off int) int {
	if i := bytes.IndexByte(src[off:], '\n'); i >= 0 {
		return off + i
	}
	return len(src)
}

// replaceSplice replaces a scalar's text by value, in the scalar's own
// style.
func replaceSplice(src []byte, lines []int, n *yaml.Node, value string) (splice, error) {
	if n.Kind == yaml.ScalarNode && n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 && n.Tag != "!vault" {
		return blockSplice(src, lines, n, value)
	}
	if n.Kind != yaml.ScalarNode || n.Tag == "!vault" {
		return splice{}, fmt.Errorf("%w: the value is not a one-line scalar", errNotEditable)
	}
	if strings.ContainsAny(value, "\n\r") || strings.ContainsFunc(value, func(r rune) bool { return r < 0x20 && r != '\t' }) {
		return splice{}, fmt.Errorf("%w: the new value spans lines", errNotEditable)
	}
	start, err := offset(src, lines, n.Line, n.Column)
	if err != nil {
		return splice{}, err
	}
	end := lineEnd(src, start)
	text := string(src[start:end])
	var span int
	switch {
	case n.Style&yaml.DoubleQuotedStyle != 0:
		span = quotedEnd(text, '"')
		if span < 0 {
			return splice{}, fmt.Errorf("%w: a quoted value spread on several lines", errNotEditable)
		}
		return splice{start: start, end: start + span, text: `"` + escapeDouble(value) + `"`}, nil
	case n.Style&yaml.SingleQuotedStyle != 0:
		span = quotedEnd(text, '\'')
		if span < 0 {
			return splice{}, fmt.Errorf("%w: a quoted value spread on several lines", errNotEditable)
		}
		return splice{start: start, end: start + span, text: "'" + strings.ReplaceAll(value, "'", "''") + "'"}, nil
	}
	// A plain scalar ends at a comment, at the end of the line, or in a
	// flow collection at a comma or a closing bracket.
	span = -1
	for _, cut := range []string{" #", ",", "]", "}"} {
		cand := text
		if i := strings.Index(cand, " #"); i >= 0 {
			cand = cand[:i]
		}
		if cut != " #" {
			if i := strings.Index(cand, cut); i >= 0 {
				cand = cand[:i]
			}
		}
		if strings.TrimRight(cand, " \t") == n.Value {
			span = len(strings.TrimRight(cand, " \t"))
			break
		}
	}
	if span < 0 {
		return splice{}, fmt.Errorf("%w: a plain value spread on several lines", errNotEditable)
	}
	repl := value
	// A plain boolean replaced by a boolean stays plain: quoting it would
	// make it text.
	if !plainSafe(value) && (!boolWord(n.Value) || !boolWord(value)) {
		repl = `"` + escapeDouble(value) + `"`
	}
	return splice{start: start, end: start + span, text: repl}, nil
}

// quotedEnd returns the length of the quoted scalar text starts with,
// closing quote included, or -1 when it does not close on the line.
func quotedEnd(text string, q byte) int {
	for i := 1; i < len(text); i++ {
		switch {
		case q == '"' && text[i] == '\\':
			i++
		case text[i] == q:
			if q == '\'' && i+1 < len(text) && text[i+1] == '\'' {
				i++
				continue
			}
			return i + 1
		}
	}
	return -1
}

func escapeDouble(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\t", `\t`)
	return r.Replace(s)
}

// boolWord reports whether s is a boolean as Ansible's YAML reads it.
func boolWord(s string) bool {
	switch strings.ToLower(s) {
	case "true", "false", "yes", "no", "on", "off":
		return true
	}
	return false
}

// plainSafe reports whether s can be written as a plain scalar and read
// back as the same text.
func plainSafe(s string) bool {
	if s == "" || strings.TrimSpace(s) != s || strings.ContainsAny(s, "#:{}[],&*!|>'\"%@`") {
		return false
	}
	switch strings.ToLower(s) {
	case "true", "false", "yes", "no", "on", "off", "null", "~", "y", "n":
		return false
	}
	return !strings.HasPrefix(s, "-") && !strings.HasPrefix(s, "?")
}

// deleteSplice removes the lines of an item of a block list.
func deleteSplice(src []byte, lines []int, seq, item *yaml.Node) (splice, error) {
	if seq == nil || seq.Kind != yaml.SequenceNode || seq.Style&yaml.FlowStyle != 0 {
		return splice{}, fmt.Errorf("%w: not an item of a block list", errNotEditable)
	}
	off, err := offset(src, lines, item.Line, item.Column)
	if err != nil {
		return splice{}, err
	}
	ls := lines[item.Line-1]
	dash := bytes.LastIndexByte(src[ls:off], '-')
	if dash < 0 || strings.TrimSpace(string(src[ls:ls+dash])) != "" {
		return splice{}, fmt.Errorf("%w: the item does not start its line", errNotEditable)
	}
	start := ls
	end := itemEnd(src, lines, item.Line, dash)
	// Items set apart by blank lines stay so: the blank lines after the
	// item go with it when blank lines come before it too.
	if item.Line >= 2 && strings.TrimSpace(string(src[lines[item.Line-2]:ls])) == "" {
		for end < len(src) {
			le := lineEnd(src, end)
			if strings.TrimSpace(string(src[end:le])) != "" {
				break
			}
			end = min(le+1, len(src))
		}
	}
	return splice{start: start, end: end}, nil
}

// itemEnd returns the offset just after the last line of the item of a
// block list that starts on line, whose dash is at column dash (from 0):
// the following lines indented further belong to it; blank lines and
// comments after it do not.
func itemEnd(src []byte, lines []int, line, dash int) int {
	last := line // the last line that belongs to the item, from 1
	for l := line + 1; l <= len(lines); l++ {
		ls := lines[l-1]
		le := lineEnd(src, ls)
		text := string(src[ls:le])
		trimmed := strings.TrimLeft(text, " ")
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if len(text)-len(trimmed) <= dash {
			break
		}
		last = l
	}
	e := lineEnd(src, lines[last-1])
	if e < len(src) {
		e++
	}
	return e
}

// appendSplice adds text, YAML at column 0, after the last entry of a
// block list or mapping, at the entries' indentation.
func appendSplice(src []byte, lines []int, n *yaml.Node, text string) (splice, error) {
	if n.Kind != yaml.SequenceNode && n.Kind != yaml.MappingNode || n.Style&yaml.FlowStyle != 0 || len(n.Content) == 0 {
		return splice{}, fmt.Errorf("%w: not a block list or mapping with entries", errNotEditable)
	}
	first := n.Content[0]
	off, err := offset(src, lines, first.Line, first.Column)
	if err != nil {
		return splice{}, err
	}
	ls := lines[first.Line-1]
	indent := off - ls
	if n.Kind == yaml.SequenceNode {
		dash := bytes.LastIndexByte(src[ls:off], '-')
		if dash < 0 {
			return splice{}, fmt.Errorf("%w: the list's items do not start their lines", errNotEditable)
		}
		indent = dash
	}
	lastEntry := n.Content[len(n.Content)-1]
	if n.Kind == yaml.MappingNode {
		lastEntry = n.Content[len(n.Content)-2]
	}
	// The end of the last entry: the line after it, past the lines
	// indented further than the entries.
	end := itemEnd(src, lines, lastEntry.Line, indent)
	pad := strings.Repeat(" ", indent)
	var b strings.Builder
	if end > 0 && src[end-1] != '\n' {
		b.WriteString("\n")
	}
	for _, l := range strings.SplitAfter(strings.TrimSuffix(text, "\n")+"\n", "\n") {
		if l == "" {
			continue
		}
		if strings.TrimSpace(l) != "" {
			b.WriteString(pad)
		}
		b.WriteString(l)
	}
	return splice{start: end, end: end, text: b.String()}, nil
}

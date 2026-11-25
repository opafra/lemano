// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

// lineWidth is the width a declaration's lines are kept to: a group's
// names are written on one line when they fit, one to a line when they do
// not.
const lineWidth = 80

// namesIndent is the indentation of a group's keys: the document's
// indentation of two spaces under spec, resources, and the group.
const namesIndent = 6

// declarationYAML writes a declaration as a YAML document: the head of
// the document and the notes of each item as comments, every mapping in
// block style, a group's names on one line when they fit, and the content
// of a file as a literal block.
func declarationYAML(d *v1alpha1.Declaration) ([]byte, error) {
	resources := &yaml.Node{Kind: yaml.SequenceNode}
	for _, g := range d.Spec.Resources {
		resources.Content = append(resources.Content, groupNode(g))
	}
	targets := mapNode(
		"names", flowSeq(d.Spec.Targets.Names),
	)
	meta := mapNode("name", scalar(d.Metadata.Name))
	if len(d.Metadata.Annotations) > 0 {
		ann := &yaml.Node{Kind: yaml.MappingNode}
		for _, k := range sortedKeys(d.Metadata.Annotations) {
			ann.Content = append(ann.Content, scalar(k), scalar(d.Metadata.Annotations[k]))
		}
		meta.Content = append(meta.Content, scalar("annotations"), ann)
	}
	root := mapNode(
		"apiVersion", scalar(d.APIVersion),
		"kind", scalar(d.Kind),
		"metadata", meta,
		"spec", mapNode("targets", targets, "resources", resources),
	)
	root.Content[0].HeadComment = comment(d.Head)

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(root); err != nil {
		return nil, fmt.Errorf("encode declaration: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode declaration: %w", err)
	}
	return buf.Bytes(), nil
}

// groupNode is one item of spec.resources: the resources of one kind.
func groupNode(g v1alpha1.DeclaredGroup) *yaml.Node {
	n := mapNode("kind", scalar(g.Kind))
	if len(g.Defaults) > 0 {
		n.Content = append(n.Content, scalar("defaults"), specNode(g.Defaults, g.DefaultsOrder))
	}
	if len(g.Names) > 0 {
		names := flowSeq(g.Names)
		if !fitsOneLine(names) {
			names.Style = 0
		}
		n.Content = append(n.Content, scalar("names"), names)
	}
	if len(g.Items) > 0 {
		items := &yaml.Node{Kind: yaml.SequenceNode}
		for _, it := range g.Items {
			items.Content = append(items.Content, itemNode(it))
		}
		n.Content = append(n.Content, scalar("items"), items)
	}
	return n
}

// itemNode is one item of a group's items.
func itemNode(it v1alpha1.DeclaredItem) *yaml.Node {
	n := mapNode("name", scalar(it.Name))
	n.HeadComment = comment(it.Comments)
	if len(it.Spec) > 0 {
		n.Content = append(n.Content, scalar("spec"), specNode(it.Spec, it.Order))
	}
	return n
}

// specNode is a mapping of spec fields in block style, in the given order,
// then any other field by name. A text of several lines is a literal
// block.
func specNode(spec map[string]any, order []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	keys := slices.Clone(order)
	for _, k := range sortedKeys(spec) {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		v, ok := spec[k]
		if !ok {
			continue
		}
		vn := valueNode(v)
		if s, isStr := v.(string); isStr && strings.Contains(s, "\n") {
			vn.Style = yaml.LiteralStyle
		}
		n.Content = append(n.Content, scalar(k), vn)
	}
	return n
}

// fitsOneLine reports whether the sequence, written in flow style under a
// group's key, stays within lineWidth.
func fitsOneLine(seq *yaml.Node) bool {
	flow := *seq
	flow.Style = yaml.FlowStyle
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&flow); err != nil {
		return false
	}
	_ = enc.Close()
	text := strings.TrimRight(buf.String(), "\n")
	return !strings.Contains(text, "\n") && namesIndent+len("names: ")+len(text) <= lineWidth
}

// valueNode encodes a value of a spec: a string, number, boolean, list or
// map.
func valueNode(v any) *yaml.Node {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return scalar(fmt.Sprint(v))
	}
	tidyItems(&n, false)
	quoteAll(&n)
	return &n
}

// quoteAll applies quoteAmbiguous to every node under n.
func quoteAll(n *yaml.Node) {
	quoteAmbiguous(n)
	for _, c := range n.Content {
		quoteAll(c)
	}
}

// itemKeyOrder is the order of the keys of an object inside a list of a
// spec (the rules and aliases of a sudoers file): what it applies to first,
// what it allows last. The other keys follow, sorted.
var itemKeyOrder = []string{"type", "name", "users", "hosts", "runAs", "options", "tags", "members", "commands"}

// shortListWidth is the longest a list of plain values nested in an object
// of a list may be to be written on one line.
const shortListWidth = 60

// tidyItems makes the objects of a list readable: their keys in the order
// of itemKeyOrder, and their short lists of plain values on one line. A
// value outside such an object keeps the encoder's form.
func tidyItems(n *yaml.Node, inItem bool) {
	switch n.Kind {
	case yaml.MappingNode:
		if inItem {
			orderKeys(n)
		}
		for i := 1; i < len(n.Content); i += 2 {
			v := n.Content[i]
			if inItem && v.Kind == yaml.SequenceNode && shortScalarList(v) {
				v.Style = yaml.FlowStyle
			}
			tidyItems(v, inItem)
		}
	case yaml.SequenceNode:
		for _, c := range n.Content {
			tidyItems(c, c.Kind == yaml.MappingNode)
		}
	}
}

// orderKeys sorts the key and value pairs of a mapping by itemKeyOrder,
// keeping the order of the other keys.
func orderKeys(n *yaml.Node) {
	rank := func(key string) int {
		if i := slices.Index(itemKeyOrder, key); i >= 0 {
			return i
		}
		return len(itemKeyOrder)
	}
	type pair struct{ k, v *yaml.Node }
	pairs := make([]pair, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		pairs = append(pairs, pair{n.Content[i], n.Content[i+1]})
	}
	slices.SortStableFunc(pairs, func(a, b pair) int { return rank(a.k.Value) - rank(b.k.Value) })
	n.Content = n.Content[:0]
	for _, p := range pairs {
		n.Content = append(n.Content, p.k, p.v)
	}
}

// shortScalarList reports whether the sequence holds plain values only and
// is short enough to be written on one line.
func shortScalarList(seq *yaml.Node) bool {
	width := 0
	for _, c := range seq.Content {
		if c.Kind != yaml.ScalarNode || strings.Contains(c.Value, "\n") {
			return false
		}
		width += len(c.Value) + 2
	}
	return len(seq.Content) > 0 && width <= shortListWidth
}

// scalar is a string scalar; the encoder quotes it where plain text would
// read as another type.
func scalar(s string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
	quoteAmbiguous(n)
	return n
}

// quoteAmbiguous double-quotes a string that a YAML 1.1 reader takes for
// a boolean or a null (yes, no, on, off, y, n, true, false, null, ~, in
// any case), so that it reads back as the string it is.
func quoteAmbiguous(n *yaml.Node) {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" || n.Style != 0 {
		return
	}
	switch strings.ToLower(n.Value) {
	case "y", "yes", "n", "no", "on", "off", "true", "false", "null", "~":
		n.Style = yaml.DoubleQuotedStyle
	}
}

// flowSeq is a sequence of strings in flow style.
func flowSeq(items []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	for _, s := range items {
		n.Content = append(n.Content, scalar(s))
	}
	return n
}

// mapNode builds a mapping from alternating keys and values.
func mapNode(kv ...any) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	for i := 0; i+1 < len(kv); i += 2 {
		n.Content = append(n.Content, scalar(kv[i].(string)), kv[i+1].(*yaml.Node))
	}
	return n
}

// comment is lines of text as the comment lines above a node.
func comment(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		if l == "" {
			out[i] = "#"
		} else {
			out[i] = "# " + l
		}
	}
	return strings.Join(out, "\n")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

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

// lineWidth is the width a declaration's lines are kept to: a resource's
// spec is written on one line when it fits, in blocks when it does not.
const lineWidth = 80

// specIndent is the indentation of a resource's spec key: the document's
// indentation of two spaces under spec, resources, and the item.
const specIndent = 6

// declarationYAML writes a declaration as a YAML document: the head of
// the document and the notes of each resource as comments, a small spec on
// one line, and the content of a file as a literal block.
func declarationYAML(d *v1alpha1.Declaration) ([]byte, error) {
	resources := &yaml.Node{Kind: yaml.SequenceNode}
	for _, r := range d.Spec.Resources {
		resources.Content = append(resources.Content, resourceNode(r))
	}
	targets := mapNode(
		"names", flowSeq(d.Spec.Targets.Names),
	)
	targets.Style = yaml.FlowStyle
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

// resourceNode is one item of spec.resources.
func resourceNode(r v1alpha1.DeclaredResource) *yaml.Node {
	item := mapNode("kind", scalar(r.Kind), "name", scalar(r.Name))
	item.HeadComment = comment(r.Comments)
	if len(r.Spec) == 0 {
		spec := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
		item.Content = append(item.Content, scalar("spec"), spec)
		return item
	}
	spec := &yaml.Node{Kind: yaml.MappingNode}
	keys := slices.Clone(r.Order)
	for _, k := range sortedKeys(r.Spec) {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	multiline := false
	for _, k := range keys {
		v, ok := r.Spec[k]
		if !ok {
			continue
		}
		n := valueNode(v)
		if s, isStr := v.(string); isStr && strings.Contains(s, "\n") {
			n.Style = yaml.LiteralStyle
			multiline = true
		}
		spec.Content = append(spec.Content, scalar(k), n)
	}
	if !multiline && fitsOneLine(spec) {
		spec.Style = yaml.FlowStyle
	}
	item.Content = append(item.Content, scalar("spec"), spec)
	return item
}

// fitsOneLine reports whether the spec, written in flow style under its
// key, stays within lineWidth.
func fitsOneLine(spec *yaml.Node) bool {
	flow := *spec
	flow.Style = yaml.FlowStyle
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&flow); err != nil {
		return false
	}
	_ = enc.Close()
	text := strings.TrimRight(buf.String(), "\n")
	return !strings.Contains(text, "\n") && specIndent+len("spec: ")+len(text) <= lineWidth
}

// valueNode encodes a value of a spec: a string, number, boolean, list or
// map.
func valueNode(v any) *yaml.Node {
	var n yaml.Node
	if err := n.Encode(v); err != nil {
		return scalar(fmt.Sprint(v))
	}
	return &n
}

// scalar is a string scalar; the encoder quotes it where plain text would
// read as another type.
func scalar(s string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
	return n
}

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

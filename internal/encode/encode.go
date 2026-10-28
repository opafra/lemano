// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package encode writes values as the JSON or YAML that commands print
// with -o.
package encode

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Output formats for -o.
const (
	// Table is the default: text for people, written by the command.
	Table = ""
	JSON  = "json"
	YAML  = "yaml"
)

// Object writes v as JSON or YAML. Both use the JSON field names; YAML is
// converted from the JSON, so both show the same fields.
func Object(w io.Writer, format string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("encode output: %w", err)
	}
	if format == JSON {
		_, err = w.Write(append(b, '\n'))
		return err
	}
	y, err := jsonToYAML(b)
	if err != nil {
		return err
	}
	_, err = w.Write(y)
	return err
}

// jsonToYAML converts a JSON document to block-style YAML, keeping the
// order of members. Strings that YAML would read as another type (NO,
// off, 1.10, null) stay quoted.
func jsonToYAML(j []byte) ([]byte, error) {
	var n yaml.Node
	if err := yaml.Unmarshal(j, &n); err != nil {
		return nil, fmt.Errorf("convert output to YAML: %w", err)
	}
	unstyle(&n)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&n); err != nil {
		return nil, fmt.Errorf("convert output to YAML: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("convert output to YAML: %w", err)
	}
	return buf.Bytes(), nil
}

// unstyle drops the flow and quoting styles JSON brings, except where a
// plain string would change type.
func unstyle(n *yaml.Node) {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.Tag == "!!str" {
			n.Style = 0
			if ambiguous(n.Value) {
				n.Style = yaml.DoubleQuotedStyle
			}
		}
	default:
		n.Style = 0
	}
	for _, c := range n.Content {
		unstyle(c)
	}
}

// ambiguous reports whether a plain YAML scalar with this text could be
// read as something other than a string, by a YAML 1.2 or a YAML 1.1
// reader.
func ambiguous(s string) bool {
	if s == "" {
		return true
	}
	switch strings.ToLower(s) {
	case "y", "n", "yes", "no", "on", "off", "true", "false", "null", "~":
		return true
	}
	if _, err := strconv.ParseFloat(strings.ReplaceAll(s, "_", ""), 64); err == nil {
		return true
	}
	if _, err := strconv.ParseInt(s, 0, 64); err == nil {
		return true
	}
	var v any
	if err := yaml.Unmarshal([]byte(s), &v); err != nil {
		return true
	}
	_, isString := v.(string)
	return !isString || v.(string) != s
}

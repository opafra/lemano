// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package encode writes values as the JSON or YAML that commands print
// with -o.
package encode

import (
	"bytes"
	"encoding/json"
	"errors"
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

// FormatVersion is the version of the documents the commands print with
// -o json or -o yaml, and of the error object. Its minor number grows
// when fields are added; its major number when a field is removed or
// changes meaning, so a reader checks the major number.
const FormatVersion = "1.0"

// Object writes v as a document in JSON or YAML. Both use the JSON field
// names; YAML is converted from the JSON, so both show the same fields.
// A document is a JSON object that carries formatVersion as its first
// member; v supplies its own when it has one first. A value that is not
// an object (an array, a string) cannot take it and is refused, so that
// no command prints a document without a version.
func Object(w io.Writer, format string, v any) error {
	return write(w, format, v, true)
}

// Unversioned is Object for a document whose own apiVersion is its
// version, which formatVersion would only repeat.
func Unversioned(w io.Writer, format string, v any) error {
	return write(w, format, v, false)
}

func write(w io.Writer, format string, v any, versioned bool) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode output: %w", err)
	}
	if versioned {
		if raw, err = withFormatVersion(raw); err != nil {
			return err
		}
	}
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "", "  "); err != nil {
		return fmt.Errorf("encode output: %w", err)
	}
	if format == JSON {
		b.WriteByte('\n')
		_, err = w.Write(b.Bytes())
		return err
	}
	y, err := jsonToYAML(b.Bytes())
	if err != nil {
		return err
	}
	_, err = w.Write(y)
	return err
}

// withFormatVersion puts formatVersion first in the JSON object raw,
// unless raw has it first already.
func withFormatVersion(raw []byte) ([]byte, error) {
	if len(raw) < 2 || raw[0] != '{' {
		return nil, errors.New("encode output: a document must be a JSON object, to carry formatVersion")
	}
	if bytes.HasPrefix(raw, []byte(`{"formatVersion":`)) {
		return raw, nil
	}
	head := []byte(`{"formatVersion":"` + FormatVersion + `"`)
	if raw[1] == '}' {
		return append(head, '}'), nil
	}
	head = append(head, ',')
	return append(head, raw[1:]...), nil
}

// ErrorBody is what the error object of -o json holds.
type ErrorBody struct {
	// Reason is the Reason of the API ("LockHeld", "Invalid", ...).
	Reason string `json:"reason"`
	// ExitCode is the exit code of the command.
	ExitCode int `json:"exitCode"`
	// Message explains the failure to people; it never holds a secret.
	Message string `json:"message"`
	// Hint is what the operator can do about it.
	Hint string `json:"hint,omitempty"`
	// Target is the target concerned.
	Target string `json:"target,omitempty"`
	// Details are the facts behind some reasons, as an object; nil for
	// the others.
	Details any `json:"details,omitempty"`
}

// WriteError writes the error object of -o json to w, as one line:
// {"formatVersion":"1.0","error":{...}}.
func WriteError(w io.Writer, e ErrorBody) error {
	doc := struct {
		FormatVersion string    `json:"formatVersion"`
		Error         ErrorBody `json:"error"`
	}{FormatVersion: FormatVersion, Error: e}
	b, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("encode error: %w", err)
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// ShellQuote quotes s for a POSIX shell when it needs quoting, for the
// commands that hints print.
func ShellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// DropValueFlag returns args without the flag name and its value, given as
// "--name value" or "--name=value". Arguments after "--" are kept.
func DropValueFlag(args []string, name string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return append(out, args[i:]...)
		case a == name:
			i++
		case strings.HasPrefix(a, name+"="):
		default:
			out = append(out, a)
		}
	}
	return out
}

// WantsJSON reports whether a command line asks for -o json: -o or
// --output with the value json, in any form pflag reads (-o json, -ojson,
// -o=json, --output json, --output=json). It reads the arguments
// themselves, so that a failure before the command ran (an unknown flag)
// still answers in JSON. Arguments after "--" are not flags.
func WantsJSON(args []string) bool {
	for i, a := range args {
		switch a {
		case "--":
			return false
		case "-o", "--output":
			if i+1 < len(args) && args[i+1] == JSON {
				return true
			}
		case "-o=json", "-ojson", "--output=json":
			return true
		}
	}
	return false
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

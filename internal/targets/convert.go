// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	yaml "go.yaml.in/yaml/v3"
)

// Limits on what one document may cost to read.
const (
	// MaxNodes is the most YAML nodes one document may expand to, counting
	// each use of an alias. It stops an alias bomb ("billion laughs"), where
	// a few lines expand to gigabytes.
	MaxNodes = 100_000
	// MaxDepth is the deepest nesting of mappings and lists accepted.
	MaxDepth = 64
)

// position is where a value or a key is in the file, and the field path
// that names it.
type position struct {
	Line, Column int
	Path         string
}

// issue is a problem found while reading one document, before it is
// attached to a file.
type issue struct {
	pos position
	msg string
}

// converter turns a YAML node tree into the plain values JSON Schema
// validates, taking every scalar's type from the schema. It records where
// each value came from, so that validation errors can name a line.
type converter struct {
	// pos and keyPos are indexed by JSON Pointer: the position of a value,
	// and of the key that names it.
	pos    map[string]position
	keyPos map[string]position
	// sch is the schema each value was read against, for error hints.
	sch map[string]*jsonschema.Schema
	// failed holds the pointers of values that could not be converted;
	// validation errors at or below them would only repeat the problem.
	failed map[string]bool

	issues []issue
	secret bool
	nodes  int
	over   bool // MaxNodes or MaxDepth was exceeded and reported
}

func newConverter() *converter {
	return &converter{
		pos:    map[string]position{},
		keyPos: map[string]position{},
		sch:    map[string]*jsonschema.Schema{},
		failed: map[string]bool{},
	}
}

func (c *converter) fail(at position, ptr, format string, args ...any) {
	c.issues = append(c.issues, issue{pos: at, msg: fmt.Sprintf(format, args...)})
	c.failed[ptr] = true
}

// convert reads n against s, which may be nil for a value the schema does
// not describe (an unknown field, reported later by the validator). It
// returns nil for a value it could not convert, after recording an issue.
func (c *converter) convert(n *yaml.Node, s *jsonschema.Schema, ptr, path string, depth int) any {
	at := position{Line: n.Line, Column: n.Column, Path: path}
	c.pos[ptr] = at
	if c.nodes++; c.nodes > MaxNodes || depth > MaxDepth {
		if !c.over {
			c.over = true
			c.fail(at, ptr, "document is nested more than %d levels or expands to more than %d values", MaxDepth, MaxNodes)
		}
		return nil
	}
	for n.Kind == yaml.AliasNode {
		if n.Alias == nil {
			c.fail(at, ptr, "alias without an anchor")
			return nil
		}
		n = n.Alias
		if c.nodes++; c.nodes > MaxNodes {
			c.fail(at, ptr, "document expands to more than %d values", MaxNodes)
			c.over = true
			return nil
		}
	}
	if n.Style&yaml.TaggedStyle != 0 {
		c.fail(at, ptr, "explicit YAML tags are not supported; the schema gives each field its type")
		return nil
	}
	s = resolve(s)
	c.sch[ptr] = s

	switch n.Kind {
	case yaml.ScalarNode:
		return c.scalar(n, s, at, ptr)
	case yaml.MappingNode:
		return c.mapping(n, s, at, ptr, path, depth)
	case yaml.SequenceNode:
		return c.sequence(n, s, at, ptr, path, depth)
	default:
		c.fail(at, ptr, "unexpected YAML node")
		return nil
	}
}

// scalar types a scalar by the schema. A string field takes the text as
// written, whatever it looks like. Any other type takes only the plain
// YAML 1.2 core forms, so quoting a value makes it a string and nothing
// is guessed.
func (c *converter) scalar(n *yaml.Node, s *jsonschema.Schema, at position, ptr string) any {
	if looksSecret(n.Value) {
		c.secret = true
		c.fail(at, ptr, secretMessage)
		return nil
	}
	types := typesOf(s)
	if types == nil || contains(types, "string") {
		return n.Value
	}
	if isPlain(n) {
		for _, t := range types {
			switch t {
			case "integer":
				if v, ok := parseInt(n.Value); ok {
					return v
				}
			case "number":
				if v, ok := parseFloat(n.Value); ok {
					return v
				}
			case "boolean":
				if v, ok := parseBool(n.Value); ok {
					return v
				}
			case "null":
				if isNull(n.Value) {
					return nil
				}
			}
		}
	}
	c.fail(at, ptr, "must be %s, got %s", describeTypes(types), describeScalar(n))
	return nil
}

func (c *converter) mapping(n *yaml.Node, s *jsonschema.Schema, at position, ptr, path string, depth int) any {
	if types := typesOf(s); types != nil && !contains(types, "object") {
		c.fail(at, ptr, "must be %s, got a mapping", describeTypes(types))
		return nil
	}
	obj := make(map[string]any, len(n.Content)/2)
	first := make(map[string]int, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		for k.Kind == yaml.AliasNode && k.Alias != nil {
			k = k.Alias
		}
		kat := position{Line: k.Line, Column: k.Column, Path: path}
		if k.Kind != yaml.ScalarNode {
			c.fail(kat, ptr, "mapping keys must be strings")
			continue
		}
		if k.Style&yaml.TaggedStyle != 0 {
			c.fail(kat, ptr, "explicit YAML tags are not supported")
			continue
		}
		if looksSecret(k.Value) {
			c.secret = true
			c.fail(kat, ptr, secretMessage)
			continue
		}
		// A key is always the text as written: NO, on and 1.10 are names.
		key := k.Value
		cptr := ptr + "/" + escapePointer(key)
		cpath := joinField(path, key)
		kat.Path = cpath
		if line, dup := first[key]; dup {
			c.fail(kat, cptr, "duplicate key; first defined on line %d", line)
			continue
		}
		first[key] = k.Line
		c.keyPos[cptr] = kat
		obj[key] = c.convert(v, propertySchema(s, key), cptr, cpath, depth+1)
	}
	return obj
}

func (c *converter) sequence(n *yaml.Node, s *jsonschema.Schema, at position, ptr, path string, depth int) any {
	if types := typesOf(s); types != nil && !contains(types, "array") {
		c.fail(at, ptr, "must be %s, got a list", describeTypes(types))
		return nil
	}
	var items *jsonschema.Schema
	if s != nil {
		items = s.Items2020
	}
	list := make([]any, 0, len(n.Content))
	for i, item := range n.Content {
		list = append(list, c.convert(item, items, ptr+"/"+strconv.Itoa(i), path+"["+strconv.Itoa(i)+"]", depth+1))
	}
	return list
}

// resolve follows $ref until it reaches a schema that says something
// about the value itself.
func resolve(s *jsonschema.Schema) *jsonschema.Schema {
	for i := 0; s != nil && s.Ref != nil && s.Types == nil && len(s.Properties) == 0 && i < 16; i++ {
		s = s.Ref
	}
	return s
}

func typesOf(s *jsonschema.Schema) []string {
	if s == nil || s.Types == nil || s.Types.IsEmpty() {
		return nil
	}
	return s.Types.ToStrings()
}

func propertySchema(s *jsonschema.Schema, key string) *jsonschema.Schema {
	if s == nil {
		return nil
	}
	if p, ok := s.Properties[key]; ok {
		return p
	}
	for re, p := range s.PatternProperties {
		if re.MatchString(key) {
			return p
		}
	}
	if ap, ok := s.AdditionalProperties.(*jsonschema.Schema); ok {
		return ap
	}
	return nil
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// isPlain reports whether the scalar was written without quotes or a
// block style, the only form that can mean a number, a boolean or null.
func isPlain(n *yaml.Node) bool {
	return n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0
}

// The plain scalar forms of the YAML 1.2 core schema. YAML 1.1's yes, no,
// on, off, y, n and sexagesimal numbers are not among them.

func parseInt(s string) (int64, bool) {
	digits := strings.TrimLeft(s, "+-")
	if len(s)-len(digits) > 1 || digits == "" || strings.Trim(digits, "0123456789") != "" {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

func parseFloat(s string) (float64, bool) {
	body := strings.TrimLeft(s, "+-")
	if len(s)-len(body) > 1 || body == "" {
		return 0, false
	}
	mantissa, exp, hasExp := strings.Cut(strings.ToLower(body), "e")
	if hasExp {
		e := strings.TrimLeft(exp, "+-")
		if len(exp)-len(e) > 1 || e == "" || strings.Trim(e, "0123456789") != "" {
			return 0, false
		}
	}
	whole, frac, hasDot := strings.Cut(mantissa, ".")
	if strings.Trim(whole, "0123456789") != "" || strings.Trim(frac, "0123456789") != "" {
		return 0, false
	}
	if whole == "" && (!hasDot || frac == "") {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}

func parseBool(s string) (bool, bool) {
	switch s {
	case "true", "True", "TRUE":
		return true, true
	case "false", "False", "FALSE":
		return false, true
	}
	return false, false
}

func isNull(s string) bool {
	switch s {
	case "", "~", "null", "Null", "NULL":
		return true
	}
	return false
}

func describeTypes(types []string) string {
	names := make([]string, len(types))
	for i, t := range types {
		switch t {
		case "string":
			names[i] = "a string"
		case "integer":
			names[i] = "an integer"
		case "number":
			names[i] = "a number"
		case "boolean":
			names[i] = "true or false"
		case "null":
			names[i] = "null"
		case "object":
			names[i] = "a mapping"
		case "array":
			names[i] = "a list"
		default:
			names[i] = t
		}
	}
	return strings.Join(names, " or ")
}

func describeScalar(n *yaml.Node) string {
	if isPlain(n) && n.Value == "" {
		return "an empty value"
	}
	return snippet(n.Value)
}

// snippet quotes the start of a value for an error message: its first
// line, cut short. A value is echoed only after it passed the secret
// check, and never more than this.
func snippet(s string) string {
	const limit = 40
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i] + "..."
	}
	if utf8.RuneCountInString(s) > limit {
		r := []rune(s)
		s = string(r[:limit]) + "..."
	}
	return strconv.Quote(s)
}

// escapePointer escapes a key for use as a JSON Pointer token (RFC 6901),
// the form in which the validator reports where an error is.
func escapePointer(key string) string {
	key = strings.ReplaceAll(key, "~", "~0")
	return strings.ReplaceAll(key, "/", "~1")
}

// joinField appends a key to a field path: spec.connector for a plain
// name, metadata.labels["os.version"] for a name that would be ambiguous.
func joinField(path, key string) string {
	if isIdentifier(key) {
		if path == "" {
			return key
		}
		return path + "." + key
	}
	return path + "[" + strconv.Quote(key) + "]"
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		letter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
		inner := i > 0 && ((r >= '0' && r <= '9') || r == '-')
		if !letter && !inner {
			return false
		}
	}
	return true
}

const secretMessage = "looks like private key material; credentials are references (agent, file:<path>, env:<NAME> or secret://<path>), never values"

// looksSecret reports whether a scalar holds private key material or
// something shaped like it. Target files hold references only, and a key
// pasted into the wrong field must not travel into an error message, a log
// or the store.
func looksSecret(s string) bool {
	for _, marker := range secretMarkers {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

var secretMarkers = []string{
	"-----BEGIN",           // a PEM block: OpenSSH, RSA, EC, PKCS8 private keys
	"PRIVATE KEY",          // the same words without the dashes
	"AGE-SECRET-KEY-",      // an age identity
	"b3BlbnNzaC1rZXktdjE",  // base64 of "openssh-key-v1", the start of an OpenSSH key body
	"LS0tLS1CRUdJTiBPUEVO", // base64 of "-----BEGIN OPEN", an OpenSSH key pasted as base64
}

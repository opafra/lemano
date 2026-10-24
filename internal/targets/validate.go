// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"

	"github.com/opafra/lemano/schemas"
)

const (
	schemaFile = "target.json"
	schemaURL  = "https://lemano.dev/schemas/target.json"

	// maxMessage bounds a validation message, which may quote a value.
	maxMessage = 300

	// labelNameRule is what an invalid label name is told. It repeats the
	// rule in the schema's patternProperties.
	labelNameRule = "letters, digits, '-', '_' and '.', starting and ending with a letter or digit, at most 63 characters"
)

// targetSchema compiles schemas/target.json once. The compiled schema is
// read-only and safe for concurrent use.
var targetSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	b, err := schemas.FS.ReadFile(schemaFile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", schemaFile, err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", schemaFile, err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(schemaURL, doc); err != nil {
		return nil, fmt.Errorf("load %s: %w", schemaFile, err)
	}
	sch, err := compiler.Compile(schemaURL)
	if err != nil {
		return nil, fmt.Errorf("compile %s: %w", schemaFile, err)
	}
	return sch, nil
})

// validate checks the converted document against the schema and returns
// what is wrong, placed at the line of the offending value or key.
//
// The messages are written here, from the kind of each failure, rather
// than taken from the validator: they name the field's own rule from the
// schema's descriptions, and a message never repeats a value that matters.
// The validator's tree is walked directly because its flattened output
// loses the kind of an error found through a $ref, and because the
// location it gives for a propertyNames failure is unreliable (the schema
// therefore never uses propertyNames). Both are known upstream
// (santhosh-tekuri/jsonschema issues 258, 276 and 282); revisit this walk
// once a release includes the fixes.
func (c *converter) validate(sch *jsonschema.Schema, inst any) []issue {
	err := sch.Validate(inst)
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return []issue{{pos: c.pos[""], msg: "the file does not match the schema"}}
	}
	var issues []issue
	c.collect(ve, &issues)
	for i := range issues {
		issues[i].msg = truncate(issues[i].msg, maxMessage)
	}
	return issues
}

func (c *converter) collect(e *jsonschema.ValidationError, out *[]issue) {
	ptr := "/" + strings.Join(escapeAll(e.InstanceLocation), "/")
	if len(e.InstanceLocation) == 0 {
		ptr = ""
	}
	if c.failedAt(ptr) {
		return
	}
	here := c.sch[ptr]
	add := func(pos position, msg string) { *out = append(*out, issue{pos: pos, msg: msg}) }

	switch k := e.ErrorKind.(type) {
	case *kind.Schema, *kind.Group, *kind.Reference:
		// Wrappers around the failures that say something.
		for _, cause := range e.Causes {
			c.collect(cause, out)
		}
	case *kind.Required:
		at := c.keyOrValue(ptr)
		for _, name := range k.Missing {
			add(position{Line: at.Line, Column: at.Column, Path: joinField(c.pos[ptr].Path, name)}, "required field is missing")
		}
	case *kind.AdditionalProperties:
		for _, name := range k.Properties {
			msg := "unknown field"
			if here != nil && len(here.PatternProperties) > 0 {
				// A mapping whose names are restricted by a pattern, which
				// only the labels are: the name is wrong, not just
				// unexpected.
				msg = "invalid name " + snippet(name) + ": " + labelNameRule
			}
			add(c.keyOrValue(ptr+"/"+escapePointer(name)), msg)
		}
	case *kind.Pattern:
		msg := snippet(k.Got) + " does not match " + snippet(k.Want)
		if here != nil && here.Description != "" {
			msg = snippet(k.Got) + " is not valid: " + here.Description
		}
		add(c.pos[ptr], msg)
	case *kind.Not, *kind.FalseSchema:
		msg := "is not allowed here"
		if here != nil && here.Description != "" {
			msg = here.Description
		}
		add(c.keyOrValue(ptr), msg)
	case *kind.Type:
		add(c.pos[ptr], fmt.Sprintf("must be %s, got %s", describeTypes(k.Want), k.Got))
	case *kind.Enum:
		add(c.pos[ptr], "must be "+oneOf(k.Want))
	case *kind.Const:
		add(c.pos[ptr], fmt.Sprintf("must be %v", k.Want))
	case *kind.MinLength:
		add(c.pos[ptr], fmt.Sprintf("must be at least %d characters long, got %d", k.Want, k.Got))
	case *kind.MaxLength:
		add(c.pos[ptr], fmt.Sprintf("must be at most %d characters long, got %d", k.Want, k.Got))
	case *kind.Minimum:
		add(c.pos[ptr], fmt.Sprintf("must be at least %s, got %s", k.Want.RatString(), k.Got.RatString()))
	case *kind.Maximum:
		add(c.pos[ptr], fmt.Sprintf("must be at most %s, got %s", k.Want.RatString(), k.Got.RatString()))
	default:
		add(c.pos[ptr], "does not match the schema ("+strings.Join(e.ErrorKind.KeywordPath(), "/")+")")
	}
}

func escapeAll(tokens []string) []string {
	out := make([]string, len(tokens))
	for i, t := range tokens {
		out[i] = escapePointer(t)
	}
	return out
}

// oneOf lists the allowed values of an enum for a message.
func oneOf(values []any) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = fmt.Sprintf("%v", v)
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return "one of " + strings.Join(parts, ", ")
}

// failedAt reports whether the value at ptr, or one above it, could not be
// converted, in which case the validator's complaint would repeat it.
func (c *converter) failedAt(ptr string) bool {
	for p := range c.failed {
		if ptr == p || strings.HasPrefix(ptr, p+"/") {
			return true
		}
	}
	return false
}

// keyOrValue is where to point a user for a problem with the value at ptr:
// at the key that names it when there is one, else at the value.
func (c *converter) keyOrValue(ptr string) position {
	if p, ok := c.keyPos[ptr]; ok {
		return p
	}
	return c.pos[ptr]
}

func truncate(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit]) + "..."
}

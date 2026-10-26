// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cond

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// MaxTextLength is the longest text of a note, placeholders included as
// written.
const MaxTextLength = 300

// Template is the text of a note: literal text and placeholders, each
// written {expression} and replaced by the value of an expression on the
// object's status. {{ and }} stand for a brace in the text.
type Template struct {
	parts []part
}

type part struct {
	// Exactly one is set: lit for text, expr for a placeholder.
	lit  string
	expr string
}

// ParseTemplate splits text into literal text and placeholders. An
// expression of a placeholder cannot hold a brace.
func ParseTemplate(text string) (Template, error) {
	if len(text) > MaxTextLength {
		return Template{}, fmt.Errorf("the text is longer than %d characters", MaxTextLength)
	}
	var (
		t   Template
		lit strings.Builder
	)
	flush := func() {
		if lit.Len() > 0 {
			t.parts = append(t.parts, part{lit: lit.String()})
			lit.Reset()
		}
	}
	for i := 0; i < len(text); i++ {
		c := text[i]
		next := byte(0)
		if i+1 < len(text) {
			next = text[i+1]
		}
		switch {
		case c == '{' && next == '{':
			lit.WriteByte('{')
			i++
		case c == '}' && next == '}':
			lit.WriteByte('}')
			i++
		case c == '}':
			return Template{}, errors.New("a } with no { before it; write }} for a brace")
		case c == '{':
			end := strings.IndexAny(text[i+1:], "{}")
			if end < 0 || text[i+1+end] != '}' {
				return Template{}, errors.New("a { with no } after it; write {{ for a brace")
			}
			expr := strings.TrimSpace(text[i+1 : i+1+end])
			if expr == "" {
				return Template{}, errors.New("an empty placeholder {}")
			}
			flush()
			t.parts = append(t.parts, part{expr: expr})
			i += 1 + end
		default:
			lit.WriteByte(c)
		}
	}
	flush()
	return t, nil
}

// Exprs lists the expressions of the placeholders, in order.
func (t Template) Exprs() []string {
	var out []string
	for _, p := range t.parts {
		if p.expr != "" {
			out = append(out, p.expr)
		}
	}
	return out
}

// Render writes the text with each placeholder replaced by its value on
// status.
func (e *Env) Render(ctx context.Context, t Template, status map[string]any) (string, error) {
	var b strings.Builder
	for _, p := range t.parts {
		if p.expr == "" {
			b.WriteString(p.lit)
			continue
		}
		v, err := e.text(ctx, p.expr, status)
		if err != nil {
			return "", fmt.Errorf("{%s}: %w", p.expr, err)
		}
		b.WriteString(v)
	}
	return b.String(), nil
}

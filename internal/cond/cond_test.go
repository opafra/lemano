// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cond

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func newEnv(t *testing.T, seal func([]byte) string) *Env {
	t.Helper()
	e, err := New(seal)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return e
}

func TestCheck(t *testing.T) {
	e := newEnv(t, nil)
	tests := []struct {
		name    string
		src     string
		want    Result
		refs    []string
		wantErr string
	}{
		{name: "comparison", src: `status.live != status.persisted`, want: Bool, refs: []string{"live", "persisted"}},
		{name: "has", src: `has(status.held) && status.held`, want: Bool, refs: []string{"held"}},
		{name: "index with a constant", src: `status["live"] == "1"`, want: Bool, refs: []string{"live"}},
		{name: "nested", src: `status.sources.exists(s, s.value == "1")`, want: Bool, refs: []string{"sources"}},
		{name: "text", src: `status.bits`, want: Text, refs: []string{"bits"}},
		{name: "empty", src: ``, want: Bool, wantErr: "empty"},
		{name: "syntax", src: `status.live ==`, want: Bool, wantErr: "ERROR"},
		{name: "undeclared variable", src: `host.name == "x"`, want: Bool, wantErr: "undeclared reference"},
		{name: "not a bool", src: `"yes"`, want: Bool, wantErr: "not a bool"},
		{name: "list in a text", src: `[1, 2]`, want: Text, wantErr: "cannot be written"},
		{name: "unknown function", src: `exec("id") == ""`, want: Bool, wantErr: "undeclared reference"},
		{name: "too long", src: `status.a == "` + strings.Repeat("x", MaxExpressionLength) + `"`, want: Bool, wantErr: "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			refs, err := e.Check(tt.src, tt.want)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Check(%q) error = %v, want one containing %q", tt.src, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Check(%q): %v", tt.src, err)
			}
			if !slices.Equal(refs, tt.refs) {
				t.Errorf("Check(%q) refs = %v, want %v", tt.src, refs, tt.refs)
			}
		})
	}
}

func TestBool(t *testing.T) {
	e := newEnv(t, nil)
	status := map[string]any{
		"live":      "1",
		"persisted": "0",
		"bits":      int64(2048),
		"held":      true,
		"sources": []any{
			map[string]any{"file": "/etc/a", "value": "1"},
			map[string]any{"file": "/etc/b", "value": "0"},
		},
	}
	tests := []struct {
		src  string
		want bool
	}{
		{`status.live != status.persisted`, true},
		{`status.live == status.persisted`, false},
		{`status.bits < 3072`, true},
		{`status.bits < 2048.5`, true}, // an integer and a double compare
		{`has(status.held) && status.held`, true},
		{`has(status.missing) && status.missing`, false},
		{`size(status.sources) > 1`, true},
		{`status.sources.exists(s, s.file == "/etc/b")`, true},
		{`status.sources.all(s, s.value == "1")`, false},
		{`status.live.startsWith("1") && status.live.matches("^[0-9]+$")`, true},
		{`words("4\t4  1\n7") == ["4", "4", "1", "7"]`, true},
		{`words("4\t4\t1\t7") == words("4 4 1 7")`, true},
		{`words("4 4 1 7") == words("4 4 1 8")`, false},
		{`words("") == []`, true},
		{`size(words("  a  b ")) == 2`, true},
	}
	for _, tt := range tests {
		got, err := e.Bool(context.Background(), tt.src, status)
		if err != nil {
			t.Errorf("Bool(%q): %v", tt.src, err)
			continue
		}
		if got != tt.want {
			t.Errorf("Bool(%q) = %v, want %v", tt.src, got, tt.want)
		}
	}
}

func TestBoolFailures(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	// A field the status lacks is an error, not false: the caller can say
	// the condition is unknown.
	if _, err := e.Bool(ctx, `status.missing == "x"`, map[string]any{}); err == nil || !strings.Contains(err.Error(), "no such key") {
		t.Errorf("a missing field: error = %v, want no such key", err)
	}
	// A bare field of another type is refused at run time.
	if _, err := e.Bool(ctx, `status.n`, map[string]any{"n": int64(1)}); err == nil {
		t.Error("a non-bool result was accepted")
	}
	// sealed() without a key fails instead of comparing with nothing.
	if _, err := e.Bool(ctx, `sealed("a") == "b"`, nil); err == nil {
		t.Error("sealed() worked without a key")
	}
}

func TestCostLimit(t *testing.T) {
	e := newEnv(t, nil)
	// A loop inside a loop over a status of a few thousand elements: the
	// expression is valid and small, and costs millions.
	list := make([]any, 3000)
	for i := range list {
		list[i] = int64(i)
	}
	status := map[string]any{"items": list}
	const src = `status.items.exists(a, status.items.exists(b, a + b == -1))`
	if _, err := e.Check(src, Bool); err != nil {
		t.Fatalf("Check: %v", err)
	}
	_, err := e.Bool(context.Background(), src, status)
	if !errors.Is(err, ErrCost) {
		t.Fatalf("error = %v, want ErrCost", err)
	}
	// A single pass over the same list is well inside the limit.
	ok, err := e.Bool(context.Background(), `status.items.exists(a, a == 2999)`, status)
	if err != nil || !ok {
		t.Errorf("a single loop: %v, %v", ok, err)
	}
}

func TestSealed(t *testing.T) {
	seal := func(b []byte) string { return "sealed:" + string(b) }
	e := newEnv(t, seal)
	status := map[string]any{"commands": []any{"sealed:ALL", "sealed:/bin/ls"}}
	got, err := e.Bool(context.Background(), `status.commands.exists(c, c == sealed("ALL"))`, status)
	if err != nil || !got {
		t.Errorf("exists ALL = %v, %v", got, err)
	}
	got, err = e.Bool(context.Background(), `status.commands.exists(c, c == sealed("/bin/cat"))`, status)
	if err != nil || got {
		t.Errorf("exists /bin/cat = %v, %v", got, err)
	}
}

func TestTemplate(t *testing.T) {
	e := newEnv(t, nil)
	status := map[string]any{
		"bits":  int64(1024),
		"ok":    true,
		"ratio": 0.5,
		"file":  "line1\nline2\x1b[31m",
		"sources": []any{
			map[string]any{"file": "/etc/a", "value": "1"},
		},
	}
	tests := []struct {
		text string
		want string
	}{
		{"plain", "plain"},
		{"{status.bits} bits", "1024 bits"},
		{"in {status.sources[0].file} with {status.sources[0].value}", "in /etc/a with 1"},
		{"{status.ok} and {status.ratio}", "true and 0.5"},
		{"{{literal}} {status.bits}", "{literal} 1024"},
		{"control: {status.file}", "control: line1 line2 [31m"},
		{"{ status.bits }", "1024"},
	}
	for _, tt := range tests {
		tpl, err := ParseTemplate(tt.text)
		if err != nil {
			t.Errorf("ParseTemplate(%q): %v", tt.text, err)
			continue
		}
		for _, src := range tpl.Exprs() {
			if _, err := e.Check(src, Text); err != nil {
				t.Errorf("Check(%q): %v", src, err)
			}
		}
		got, err := e.Render(context.Background(), tpl, status)
		if err != nil {
			t.Errorf("Render(%q): %v", tt.text, err)
			continue
		}
		if got != tt.want {
			t.Errorf("Render(%q) = %q, want %q", tt.text, got, tt.want)
		}
	}
}

func TestTemplateErrors(t *testing.T) {
	for _, text := range []string{"{", "}", "{status.a", "a } b", "{}", "{ }", "{status.a {x}}", strings.Repeat("x", MaxTextLength+1)} {
		if _, err := ParseTemplate(text); err == nil {
			t.Errorf("ParseTemplate(%q) succeeded", text)
		}
	}
}

func TestRenderLongValue(t *testing.T) {
	e := newEnv(t, nil)
	tpl, err := ParseTemplate("{status.v}")
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Render(context.Background(), tpl, map[string]any{"v": strings.Repeat("a", 500)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) > maxValueLength+3 || !strings.HasSuffix(got, "...") {
		t.Errorf("a long value was not cut: %d bytes", len(got))
	}
}

func TestRenderFailsOnList(t *testing.T) {
	e := newEnv(t, nil)
	tpl, err := ParseTemplate("{status.l}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Render(context.Background(), tpl, map[string]any{"l": []any{"a"}}); err == nil {
		t.Error("a list was written in a text")
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// e2eDir is where the end-to-end tests live, relative to the repository
// root.
const e2eDir = "test/e2e"

// Reason says why a test was selected.
type Reason struct {
	Test string `json:"test"`
	// File is the changed file that chose the test; empty for the tests
	// that are there for another reason (Why says which).
	File string `json:"file,omitempty"`
	Why  string `json:"why"`
}

// Selection is the result of Select.
type Selection struct {
	// Full is set when the whole suite is selected.
	Full bool `json:"full"`
	// FullBecause names the changed files that made it so, and why.
	FullBecause []string `json:"fullBecause,omitempty"`
	// Tests are the selected tests, sorted; every test when Full is set.
	Tests []string `json:"tests"`
	// Reasons say why each test is there.
	Reasons []Reason `json:"reasons"`
	// Ignored are the changed files that no end-to-end test depends on.
	Ignored []string `json:"ignored,omitempty"`
}

// Select decides which tests the changed files (repository-relative, with
// forward slashes) reach. root is the repository root, where the test
// files are read to find which tests use what a changed test file declares.
func Select(root string, changed []string, tests []Test) (Selection, error) {
	var sel Selection
	picked := map[string][]Reason{}
	add := func(r Reason) { picked[r.Test] = append(picked[r.Test], r) }

	var e2eChanged []string
	for _, f := range changed {
		f = path.Clean(filepath.ToSlash(f))
		switch {
		case isE2EGo(f):
			e2eChanged = append(e2eChanged, f)
		case matchAny(Ignored, f):
			sel.Ignored = append(sel.Ignored, f)
		case matchAny(Everything, f):
			sel.FullBecause = append(sel.FullBecause, f+": a change that every test depends on")
		default:
			found := false
			for _, t := range tests {
				if matchAny(t.Paths, f) {
					add(Reason{Test: t.Name, File: f, Why: "runs code in " + f})
					found = true
				}
			}
			if !found {
				sel.FullBecause = append(sel.FullBecause, f+": no test claims it")
			}
		}
	}

	if len(e2eChanged) > 0 {
		users, err := testFilesUsing(root, e2eChanged)
		if err != nil {
			return sel, err
		}
		for _, f := range e2eChanged {
			for _, t := range tests {
				switch {
				case path.Join(e2eDir, t.File) == f:
					add(Reason{Test: t.Name, File: f, Why: "is changed itself"})
				case slices.Contains(users[f], path.Join(e2eDir, t.File)):
					add(Reason{Test: t.Name, File: f, Why: "uses what " + f + " declares"})
				}
			}
		}
	}

	if len(sel.FullBecause) > 0 {
		sel.Full = true
		for _, t := range tests {
			sel.Tests = append(sel.Tests, t.Name)
			sel.Reasons = append(sel.Reasons, Reason{Test: t.Name, Why: "the whole suite runs"})
		}
		sort.Strings(sel.Tests)
		return sel, nil
	}

	if len(picked) > 0 {
		for _, t := range tests {
			if t.Labels&Smoke != 0 && picked[t.Name] == nil {
				add(Reason{Test: t.Name, Why: "smoke test, always added"})
			}
		}
	}
	for _, t := range tests {
		sel.Reasons = append(sel.Reasons, picked[t.Name]...)
		if picked[t.Name] != nil {
			sel.Tests = append(sel.Tests, t.Name)
		}
	}
	sort.Strings(sel.Tests)
	return sel, nil
}

// RunPattern is the regular expression for go test -run that selects the
// tests, or "." for the whole suite, or "" for none.
func (s Selection) RunPattern() string {
	switch {
	case s.Full:
		return "."
	case len(s.Tests) == 0:
		return ""
	}
	return "^(" + strings.Join(s.Tests, "|") + ")$"
}

func isE2EGo(f string) bool {
	return path.Dir(f) == e2eDir && strings.HasSuffix(f, ".go")
}

// matchAny reports whether f matches one of the patterns.
func matchAny(patterns []string, f string) bool {
	for _, p := range patterns {
		if re, err := globRegexp(p); err == nil && re.MatchString(f) {
			return true
		}
	}
	return false
}

// globRegexp turns a repository-relative glob into a regular expression:
// "*" matches within one path element, "**" across elements ("**/" also
// matches nothing), "?" one character, and "{a,b}" either.
func globRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	braces := 0
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; c {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				i++
				if i+1 < len(glob) && glob[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '{':
			braces++
			b.WriteString("(?:")
		case '}':
			if braces == 0 {
				return nil, fmt.Errorf("pattern %q: unmatched }", glob)
			}
			braces--
			b.WriteString(")")
		case ',':
			if braces > 0 {
				b.WriteString("|")
			} else {
				b.WriteString(",")
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	if braces != 0 {
		return nil, fmt.Errorf("pattern %q: unmatched {", glob)
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// testFilesUsing returns, for each changed end-to-end file, the test files
// that mention a function, type, constant or variable it declares at the
// top level (methods are reached through their type). A helper that
// another file uses changes what that file's tests do; a name that only
// looks the same selects a test too many, which is safe.
func testFilesUsing(root string, changed []string) (map[string][]string, error) {
	dir := filepath.Join(root, filepath.FromSlash(e2eDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", e2eDir, err)
	}
	declared := map[string]map[string]bool{}
	used := map[string]map[string]bool{}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		rel := path.Join(e2eDir, e.Name())
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", rel, err)
		}
		declared[rel] = topLevelNames(f)
		names := map[string]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				names[id.Name] = true
			}
			return true
		})
		used[rel] = names
	}
	out := map[string][]string{}
	for _, c := range changed {
		for other, names := range used {
			if other == c {
				continue
			}
			for d := range declared[c] {
				if names[d] {
					out[c] = append(out[c], other)
					break
				}
			}
		}
		sort.Strings(out[c])
	}
	return out, nil
}

func topLevelNames(f *ast.File) map[string]bool {
	names := map[string]bool{}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && !strings.HasPrefix(d.Name.Name, "Test") && d.Name.Name != "init" {
				names[d.Name.Name] = true
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					names[s.Name.Name] = true
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.Name != "_" {
							names[n.Name] = true
						}
					}
				}
			}
		}
	}
	return names
}

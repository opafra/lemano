// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// smokeCount and smokeSeconds bound the smoke set: it runs with every
// selection, so it must stay short. The seconds are those recorded in the
// table.
const (
	smokeCount   = 16
	smokeSeconds = 120
)

// repoFiles lists the files of the checkout, relative to the root. The
// working tree stands in for the index, so nothing here depends on git
// being installed.
func repoFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch rel {
			case ".git", "lab/.state", "bin", "site/public", "site/resources", "site/node_modules":
				return filepath.SkipDir
			}
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// e2eTests parses the test files of test/e2e (whatever their build tags)
// and returns the file of each top-level test function.
func e2eTests(t *testing.T, root string) map[string]string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(e2eDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]string{}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") || fn.Name.Name == "TestMain" {
				continue
			}
			if fn.Type.Params == nil || len(fn.Type.Params.List) != 1 {
				continue
			}
			if star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr); !ok || exprName(star.X) != "testing.T" {
				continue
			}
			tests[fn.Name.Name] = e.Name()
		}
	}
	return tests
}

func exprName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.SelectorExpr:
		return exprName(e.X) + "." + e.Sel.Name
	case *ast.Ident:
		return e.Name
	}
	return ""
}

func testRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// TestTableListsEveryTest: every top-level test of test/e2e is in the
// table, in its own file, and every entry names a test that exists.
func TestTableListsEveryTest(t *testing.T) {
	found := e2eTests(t, testRoot(t))
	seen := map[string]bool{}
	for _, e := range Table {
		if seen[e.Name] {
			t.Errorf("%s is in the table twice", e.Name)
		}
		seen[e.Name] = true
		file, ok := found[e.Name]
		switch {
		case !ok:
			t.Errorf("the table lists %s, which test/e2e does not have", e.Name)
		case file != e.File:
			t.Errorf("%s is in %s, not in %s", e.Name, file, e.File)
		}
		if len(e.Paths) == 0 {
			t.Errorf("%s claims no path: name the code it exercises", e.Name)
		}
	}
	for name, file := range found {
		if !seen[name] {
			t.Errorf("%s (%s) is not in the table: add it to test/e2e/selection/table.go", name, file)
		}
	}
}

// TestEveryPatternMatchesAFile: a pattern that matches nothing is a typo
// or names code that has moved, and the test it belongs to would never be
// selected for it.
func TestEveryPatternMatchesAFile(t *testing.T) {
	files := repoFiles(t, testRoot(t))
	check := func(owner, pattern string) {
		re, err := globRegexp(pattern)
		if err != nil {
			t.Errorf("%s: %v", owner, err)
			return
		}
		for _, f := range files {
			if re.MatchString(f) {
				return
			}
		}
		t.Errorf("%s: the pattern %q matches no file", owner, pattern)
	}
	for _, e := range Table {
		for _, p := range e.Paths {
			check(e.Name, p)
		}
	}
	for _, p := range Ignored {
		check("Ignored", p)
	}
	for _, p := range Everything {
		check("Everything", p)
	}
}

// TestSmokeSetStaysShort: the smoke tests run with every selection.
func TestSmokeSetStaysShort(t *testing.T) {
	count, secs := 0, 0
	for _, e := range Table {
		if e.Labels&Smoke == 0 {
			continue
		}
		count++
		secs += e.Secs
		if e.Labels&(Slow|Disruptive) != 0 {
			t.Errorf("%s is a smoke test and also slow or disruptive", e.Name)
		}
	}
	if count == 0 {
		t.Error("the table has no smoke test")
	}
	if count > smokeCount {
		t.Errorf("%d smoke tests: more than %d", count, smokeCount)
	}
	if secs > smokeSeconds {
		t.Errorf("the smoke tests took %d s in the recorded run: more than %d s", secs, smokeSeconds)
	}
}

// TestLabelsAreConsistent: a test that changes a shared host holds it
// exclusively, and every entry names a test file.
func TestLabelsAreConsistent(t *testing.T) {
	root := testRoot(t)
	for _, e := range Table {
		if e.Labels&Disruptive != 0 && e.Labels&Exclusive == 0 {
			t.Errorf("%s changes a shared host and must be exclusive", e.Name)
		}
		if !strings.HasSuffix(e.File, "_e2e_test.go") {
			t.Errorf("%s: %s is not a test file of test/e2e", e.Name, e.File)
		}
		if _, err := os.Stat(filepath.Join(root, e2eDir, e.File)); err != nil {
			t.Errorf("%s: %v", e.Name, err)
		}
	}
}

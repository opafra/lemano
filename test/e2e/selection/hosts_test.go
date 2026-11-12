// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// composeHosts returns the hosts of lab/compose.yaml: its services, except
// the ones that run the tests.
func composeHosts(t *testing.T, root string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "lab", "compose.yaml")) //nolint:gosec // a file of the checkout
	if err != nil {
		t.Fatal(err)
	}
	var hosts []string
	inServices := false
	service := regexp.MustCompile(`^  ([a-z0-9][a-z0-9-]*):\s*$`)
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case line == "services:":
			inServices = true
		case inServices && len(line) > 0 && line[0] != ' ' && line[0] != '#':
			inServices = false
		}
		if m := service.FindStringSubmatch(line); inServices && m != nil && !strings.HasPrefix(m[1], "tests") {
			hosts = append(hosts, m[1])
		}
	}
	return hosts
}

// Calls that stand for every host that has a target file of its own in the
// lab's state folder (the six hosts the tests iterate over), and the files
// of the state folder that stand for hosts no target file lists.
var (
	everyBaseHostCalls = []string{"forEachHost", "labHosts"}
	stateFolderHosts   = map[string][]string{
		"jump": {"bastion", "behind-bastion"},
	}
)

// testHosts returns, for every top-level test of test/e2e, the lab hosts
// it can reach: the host names and the constants that hold one that appear
// in the test or in any function of the package that it calls, however far.
// A call that picks a host from the lab's target files stands for the
// hosts with a target file of their own, which are the ones in base.
func testHosts(t *testing.T, root string, hosts []string) map[string]testUse {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(e2eDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	funcs := map[string][]*ast.FuncDecl{}
	consts := map[string]string{}
	var tests []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				funcs[d.Name.Name] = append(funcs[d.Name.Name], d)
				if d.Recv == nil && strings.HasPrefix(d.Name.Name, "Test") && d.Name.Name != "TestMain" {
					tests = append(tests, d.Name.Name)
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					vs, ok := s.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, n := range vs.Names {
						if i < len(vs.Values) {
							if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
								if v, err := strconv.Unquote(lit.Value); err == nil {
									consts[n.Name] = v
								}
							}
						}
					}
				}
			}
		}
	}

	out := map[string]testUse{}
	for _, name := range tests {
		seen := map[string]bool{}
		found := map[string]bool{}
		iterates := false
		queue := []string{name}
		for len(queue) > 0 {
			fn := queue[0]
			queue = queue[1:]
			if seen[fn] {
				continue
			}
			seen[fn] = true
			if fn == "pickHost" {
				// It picks one host out of the lab, preferring the names it is
				// given: those are what the test needs.
				continue
			}
			if fn == "noSudoHost" {
				// It finds the lab's host without sudo, which is this one.
				found["debian-12-nosudo"] = true
				continue
			}
			if slices.Contains(everyBaseHostCalls, fn) {
				iterates = true
			}
			for _, decl := range funcs[fn] {
				ast.Inspect(decl, func(n ast.Node) bool {
					if fn == name {
						// What the test itself names, in a table of its own
						// too.
						collectHost(n, consts, hosts, found)
					}
					switch n := n.(type) {
					case nil:
						return false
					case *ast.Ident:
						if _, ok := funcs[n.Name]; ok {
							queue = append(queue, n.Name)
						}
					case *ast.CallExpr:
						// A host the test hands to a call is a host it
						// uses; one that only sits in a table is not.
						for _, arg := range n.Args {
							ast.Inspect(arg, func(m ast.Node) bool {
								collectHost(m, consts, hosts, found)
								return true
							})
						}
					}
					return true
				})
			}
		}
		var list []string
		for h := range found {
			list = append(list, h)
		}
		sort.Strings(list)
		out[name] = testUse{Hosts: list, Iterates: iterates}
	}
	return out
}

// collectHost adds the lab host that a node names, if it names one.
func collectHost(n ast.Node, consts map[string]string, hosts []string, found map[string]bool) {
	switch n := n.(type) {
	case *ast.Ident:
		if v, ok := consts[n.Name]; ok && slices.Contains(hosts, v) {
			found[v] = true
		}
	case *ast.BasicLit:
		if n.Kind != token.STRING {
			return
		}
		v, err := strconv.Unquote(n.Value)
		if err != nil {
			return
		}
		if slices.Contains(hosts, v) {
			found[v] = true
		}
		for _, h := range stateFolderHosts[v] {
			found[h] = true
		}
	}
}

// testUse is what a test reaches in the lab: the hosts it names, and
// whether it also runs over the lab's hosts as a whole (forEachHost,
// labHosts, pickHost), whichever the lab has.
type testUse struct {
	Hosts    []string
	Iterates bool
}

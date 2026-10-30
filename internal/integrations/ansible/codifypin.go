// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// pinOf splits a package name pinned to a version: "nginx=1.24" (the
// apt form) or "nginx-1.24.0-1.el9" (the dnf form, when the name is the
// package's). It returns the separator and the version, or ok false.
func pinOf(entry, pkg string) (sep, version string, ok bool) {
	for _, s := range []string{"=", "-"} {
		if v, found := strings.CutPrefix(entry, pkg+s); found && v != "" && v[0] >= '0' && v[0] <= '9' {
			return s, v, true
		}
	}
	return "", "", false
}

// driftedPin updates the version a task pins a package to, when the
// servers run another one: in the task (a name or an item of its list of
// names), or where the variable holding the pinned name is defined.
func (c *codifier) driftedPin(f *Finding, hostIdx []int, pkg string) {
	h0 := &c.hosts[hostIdx[0]]
	t := taskFor(h0, checked(&h0.Check, f.ID))
	if t == nil {
		f.NotPatched = "the task's result was not found"
		return
	}
	file, line, ok := splitPlace(t.Path)
	if !ok {
		f.NotPatched = "the task's place is not known"
		return
	}
	src, err := c.readFile(file)
	if err != nil {
		f.NotPatched = "the task's file could not be read"
		return
	}
	root, err := parseYAML(src)
	if err != nil {
		f.NotPatched = "the task's file does not parse"
		return
	}
	tpath, task := taskNode(root, line)
	if task == nil {
		f.NotPatched = fmt.Sprintf("no task starts at %s:%d", c.rel(file), line)
		return
	}
	key, args := moduleArgs(task, t.Action)
	name := mapValue(args, "name")
	// The entry that names the package, and where it is.
	var entry *yaml.Node
	path := append(slices.Clone(tpath), key, "name")
	switch {
	case name == nil:
	case name.Kind == yaml.ScalarNode:
		entry = name
	case name.Kind == yaml.SequenceNode:
		// The item that pins the package, else the one variable item.
		vars := -1
		for i, it := range name.Content {
			if _, _, ok := pinOf(it.Value, pkg); ok && it.Kind == yaml.ScalarNode {
				entry, path = it, append(path, i)
				break
			}
			if simpleVar.MatchString(it.Value) {
				vars = i
			}
		}
		if entry == nil && vars >= 0 {
			entry, path = name.Content[vars], append(path, vars)
		}
	}
	if entry == nil {
		f.NotPatched = "the task pins no version codify can read: change it by hand"
		return
	}
	// The servers' versions.
	values := map[string]string{}
	for _, i := range hostIdx {
		if it := object(&c.hosts[i], f.ID); it != nil {
			values[c.hosts[i].Host] = statusString(it, "version")
		}
	}
	if m := simpleVar.FindStringSubmatch(entry.Value); m != nil {
		old := t.Args["name"]
		for _, n := range splitNames(old) {
			if _, _, ok := pinOf(n, pkg); ok {
				old = n
			}
		}
		sep, _, ok := pinOf(old, pkg)
		if !ok {
			f.NotPatched = "the variable " + m[1] + " does not hold a pinned name: change it by hand"
			return
		}
		named := map[string]string{}
		for h, v := range values {
			named[h] = pkg + sep + v
		}
		f.Changes = append(f.Changes, fmt.Sprintf("version: %s -> %s", old, firstValue(named)))
		where, note, why := c.editVar(m[1], old, t.Origins["name"], roleDir(file), named, t)
		if why != "" {
			f.NotPatched = why
			return
		}
		f.Edits = append(f.Edits, where)
		if note != "" {
			f.Notes = append(f.Notes, note)
		}
		return
	}
	sep, cur, ok := pinOf(entry.Value, pkg)
	if !ok {
		f.NotPatched = "the task pins no version: codify does not edit package tasks otherwise"
		return
	}
	f.Changes = append(f.Changes, fmt.Sprintf("version: %s -> %s", cur, firstValue(values)))
	if !c.inProject(file) {
		f.NotPatched = notInProject
		return
	}
	if !c.uniform(t, values) {
		if o := c.others(t.Path); len(o) > 0 {
			f.NotPatched = "the pin is a literal of a task " + protected(o) + "; make it a variable, then run codify again"
		} else {
			f.NotPatched = "the version differs between the hosts, and the task pins it as a literal: make it a variable, then run codify again"
		}
		return
	}
	c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editReplace, Path: path, Value: pkg + sep + firstValue(values)})
	f.Edits = append(f.Edits, fmt.Sprintf("%s:%d %s (a literal)", c.rel(file), entry.Line, pkg+sep+cur))
}

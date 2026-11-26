// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"fmt"
	"slices"
	"strings"

	"github.com/opafra/lemano/internal/files"
)

// sudoersParts are the entries of a sudoers file as a record holds them.
type sudoersParts struct {
	rules, aliases, defaults, includes []any
}

func sudoersOf(st map[string]any) sudoersParts {
	var p sudoersParts
	p.rules, _ = st["rules"].([]any)
	p.aliases, _ = st["aliases"].([]any)
	p.defaults, _ = st["defaults"].([]any)
	p.includes, _ = st["includes"].([]any)
	return p
}

func (p sudoersParts) empty() bool {
	return len(p.rules)+len(p.aliases)+len(p.defaults)+len(p.includes) == 0
}

// simple reports whether the file holds one rule that the fields of a
// single rule say whole: no alias, Defaults line or include, no option, no
// tag but NOPASSWD, and a run-as list that is absent or not empty.
func (p sudoersParts) simple() bool {
	if len(p.rules) != 1 || len(p.aliases)+len(p.defaults)+len(p.includes) > 0 {
		return false
	}
	rule, _ := p.rules[0].(map[string]any)
	if len(strList(rule["options"])) > 0 {
		return false
	}
	for _, t := range strList(rule["tags"]) {
		if t != "NOPASSWD" {
			return false
		}
	}
	if run, ok := rule["runAs"].(string); ok && run == "" {
		return false
	}
	return true
}

// declareSudoRule declares a sudoers file. A file that holds one plain
// rule is declared by the fields of a rule; any other by its content in
// structured form: its Defaults lines, aliases, rules and includes, each in
// the order of the file. A command is written unless it looks like a
// secret.
func declareSudoRule(c *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	p := sudoersOf(st)
	switch {
	case p.empty():
		return map[string]any{}, nil
	case p.simple():
		return declareSimpleSudoRule(c, p)
	}
	spec := map[string]any{}
	var notes []string
	var defaults []any
	for i, d := range strList(p.defaults) {
		line, _ := d.(string)
		if r := secretRule(line); r != "" {
			notes = append(notes, fmt.Sprintf("Defaults line %d left out: it looks like it holds a secret: %s", i+1, r))
			continue
		}
		defaults = append(defaults, line)
	}
	setIf(spec, "defaults", defaults)
	var aliases []any
	for _, a := range p.aliases {
		alias, _ := a.(map[string]any)
		out := map[string]any{"type": str(alias, "type"), "name": str(alias, "name")}
		if members := strList(alias["members"]); len(members) > 0 {
			out["members"] = members
		}
		if cmds, ok := alias["commands"].([]any); ok {
			shown, n, why := c.shownCommands(cmds)
			setIf(out, "commands", shown)
			if n > 0 {
				notes = append(notes, fmt.Sprintf("alias %s: %s left out: %s", str(alias, "name"), plural(n, "command"), why))
			}
		}
		aliases = append(aliases, out)
	}
	setIf(spec, "aliases", aliases)
	var rules []any
	for i, r := range p.rules {
		rule, _ := r.(map[string]any)
		out := map[string]any{"users": strList(rule["users"])}
		if hosts := strList(rule["hosts"]); !slices.Equal(hosts, []any{"ALL"}) {
			setIf(out, "hosts", hosts)
		}
		if run, ok := rule["runAs"].(string); ok {
			out["runAs"] = run
		}
		setIf(out, "options", strList(rule["options"]))
		setIf(out, "tags", strList(rule["tags"]))
		cmds, _ := rule["commands"].([]any)
		shown, n, why := c.shownCommands(cmds)
		setIf(out, "commands", shown)
		if n > 0 {
			notes = append(notes, fmt.Sprintf("rule %d: %s left out: %s", i+1, plural(n, "command"), why))
		}
		rules = append(rules, out)
	}
	setIf(spec, "rules", rules)
	setIf(spec, "includes", strList(p.includes))
	return spec, notes
}

// declareSimpleSudoRule declares a file that holds one plain rule.
func declareSimpleSudoRule(c *declareContext, p sudoersParts) (map[string]any, []string) {
	spec := map[string]any{}
	rule, _ := p.rules[0].(map[string]any)
	var users []any
	for _, u := range strList(rule["users"]) {
		name, _ := u.(string)
		if g, ok := strings.CutPrefix(name, "%"); ok && len(strList(rule["users"])) == 1 {
			spec["group"] = g
			continue
		}
		users = append(users, u)
	}
	setIf(spec, "users", users)
	setIf(spec, "hosts", strList(rule["hosts"]))
	if run, ok := rule["runAs"].(string); ok {
		setIf(spec, "runAs", run)
	} else {
		spec["runAs"] = "root"
	}
	if no, ok := flag(rule, "nopasswd"); ok {
		spec["nopasswd"] = no
	}
	cmds, _ := rule["commands"].([]any)
	shown, n, why := c.shownCommands(cmds)
	if n > 0 {
		// A rule without all its commands says less than the file does:
		// none is written.
		return spec, []string{"commands left out: " + why}
	}
	setIf(spec, "commands", shown)
	return spec, nil
}

// shownCommands gives the commands of a rule or an alias that may be
// written, in order, with how many are left out and the first reason: a
// command is written unless it looks like a secret.
func (c *declareContext) shownCommands(sealed []any) (shown []any, left int, why string) {
	for _, s := range sealed {
		hash, _ := s.(string)
		text, w := c.shownOrdinary(hash)
		if w != "" {
			left++
			if why == "" {
				why = w
			}
			continue
		}
		shown = append(shown, text)
	}
	return shown, left, why
}

// secretRule says by which rule a Defaults line looks like a secret, or
// "". A Defaults line can pass options to a program (mailerflags), so it
// is judged as a command line.
func secretRule(line string) string {
	return files.SecretCommand(line)
}

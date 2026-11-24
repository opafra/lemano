// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"strings"
)

// countedReason is how many objects of a kind a declaration leaves out
// for one reason.
type countedReason struct {
	kind, reason string
	n            int
}

// countedObjects are the listed objects a declaration leaves out, counted
// by kind and reason.
type countedObjects []countedReason

// add counts one more object of the kind under the reason.
func (c *countedObjects) add(kind, reason string) {
	for i := range *c {
		if (*c)[i].kind == kind && (*c)[i].reason == reason {
			(*c)[i].n++
			return
		}
	}
	*c = append(*c, countedReason{kind: kind, reason: reason, n: 1})
}

// total is the number of objects counted.
func (c countedObjects) total() int {
	n := 0
	for _, r := range c {
		n += r.n
	}
	return n
}

// of returns what is counted for the kind, by reason.
func (c countedObjects) of(kind string) []countedReason {
	var out []countedReason
	for _, r := range c {
		if r.kind == kind {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b countedReason) int { return strings.Compare(a.reason, b.reason) })
	return out
}

// undeclarableReason says why the object has nothing a declaration can
// write, when its kind's declared shape cannot express it, or "" when it
// can. The reason is the same for every object it covers, so that they are
// counted together. An object with nothing declarable is not written as an
// item with an empty spec: it is counted.
func undeclarableReason(kind string, status map[string]any) string {
	switch kind {
	case "FirewallRule":
		if str(status, "entry") == "policy" {
			return "default policies of chains, directions and zones, which a rule does not declare"
		}
	case "SudoRule":
		rules, _ := status["rules"].([]any)
		aliases, _ := status["aliases"].([]any)
		defaults, _ := status["defaults"].([]any)
		includes, _ := status["includes"].([]any)
		if len(rules) != 1 || len(aliases)+len(defaults)+len(includes) > 0 {
			return "sudoers files with more than one rule, or with aliases, Defaults lines or includes, which one rule does not declare"
		}
	}
	return ""
}

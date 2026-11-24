// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package attribution

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// FirewallTools are the programs that change a firewall's rules. A sudo
// command that runs one of them, in the period a firewall rule was found
// added, removed or changed, is evidence for it: such a command names the
// rule by words (a port, a service, a profile) that the rule's own status
// does not always hold, so no path names it.
//
// A tool run through another program (sh -c, env) is not seen.
var FirewallTools = []string{"ufw", "firewall-cmd", "nft", "iptables", "ip6tables", "iptables-nft"}

// firewallCommand reports whether the command runs a firewall tool.
func firewallCommand(c CommandEvent) bool {
	return slices.Contains(FirewallTools, path.Base(program(c.Command)))
}

// firewallCommands returns the commands that are evidence for a firewall
// rule: every firewall tool run in the period. When some of them also
// name something of the rule (its port, an address or a word of its
// comment), only those count, so that a rule is not attributed to the
// command that changed another one.
func firewallCommands(o Object, cmds []CommandEvent) []CommandEvent {
	var tools, named []CommandEvent
	details := firewallDetails(o)
	for _, c := range cmds {
		if !firewallCommand(c) {
			continue
		}
		tools = append(tools, c)
		if namesDetail(c.Command, details) {
			named = append(named, c)
		}
	}
	if len(named) > 0 {
		return named
	}
	return tools
}

// firewallDetails are the words of a rule's status that a command
// changing it would hold: its port, source, destination and the words of
// its comment.
func firewallDetails(o Object) map[string]bool {
	d := map[string]bool{}
	for _, st := range o.Statuses {
		for _, f := range []string{"port", "source", "destination"} {
			if v, ok := st[f]; ok {
				if s := strings.TrimSpace(fmt.Sprint(v)); s != "" && s != "any" {
					d[s] = true
				}
			}
		}
		if c, ok := st["comment"].(string); ok {
			for w := range strings.FieldsSeq(c) {
				d[w] = true
			}
		}
	}
	return d
}

// namesDetail reports whether a command line holds one of the details,
// as a word or as a part of a word split at a slash (8080/tcp).
func namesDetail(cmd string, details map[string]bool) bool {
	for _, w := range strings.FieldsFunc(cmd, func(r rune) bool { return strings.ContainsRune(separators, r) }) {
		if details[w] {
			return true
		}
		for part := range strings.SplitSeq(w, "/") {
			if details[part] {
				return true
			}
		}
	}
	return false
}

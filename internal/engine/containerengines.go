// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"strings"
)

// engineRule is the rule a declaration counts firewall rules under.
const engineRule = "declared by the container engine, not on the host"

// containerEngine lists what a container engine documents of the firewall
// rules it creates and keeps up to date itself: a declaration of the host
// would only fight it. An engine is data here, one entry each.
type containerEngine struct {
	name string
	// tables are the nftables tables the engine owns, as "family table".
	tables []string
	// chains are the chains the engine creates, whatever table holds them.
	chains []string
	// chainPrefixes start the names of the chains the engine creates for
	// each network or port it publishes.
	chainPrefixes []string
	// userChains are chains the engine jumps to that the administrator
	// fills: the jump is the engine's, the rules in the chain are not.
	userChains []string
}

// containerEngines are the engines whose rules a declaration leaves out.
// Only the engine whose names are checked against its own documentation is
// listed. The chains of other engines (Podman's netavark, CNI plugins) are
// added when their names are checked; until then their rules are declared
// like any other.
var containerEngines = []containerEngine{
	{
		name:   "docker",
		tables: []string{"ip docker-bridges", "ip6 docker-bridges"},
		chains: []string{
			"DOCKER", "DOCKER-FORWARD", "DOCKER-BRIDGE", "DOCKER-INTERNAL", "DOCKER-CT", "DOCKER-INGRESS",
			// The embedded DNS server's address translation, as a host
			// running the engine lists it.
			"DOCKER_OUTPUT", "DOCKER_POSTROUTING",
		},
		userChains: []string{"DOCKER-USER"},
	},
}

// ownedByContainerEngine reports whether the status of a FirewallRule
// object is a rule, or a base chain's policy, that a container engine
// creates: it is in a table the engine owns, in a chain it creates, or it
// jumps to one.
func ownedByContainerEngine(status map[string]any) bool {
	if str(status, "backend") != "nftables" {
		return false
	}
	table := str(status, "family") + " " + str(status, "table")
	chain := str(status, "chain")
	target := ruleJumpTarget(str(status, "expression"))
	for _, e := range containerEngines {
		switch {
		case slices.Contains(e.tables, table), e.createsChain(chain), e.createsChain(target), slices.Contains(e.userChains, target):
			return true
		}
	}
	return false
}

// createsChain reports whether the engine creates the chain named name.
func (e containerEngine) createsChain(name string) bool {
	if name == "" {
		return false
	}
	if slices.Contains(e.chains, name) {
		return true
	}
	for _, p := range e.chainPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// ruleJumpTarget returns the chain a rule's expression jumps or goes to, or
// "" when it does neither.
func ruleJumpTarget(expression string) string {
	f := strings.Fields(expression)
	for i := len(f) - 2; i >= 0; i-- {
		if f[i] == "jump" || f[i] == "goto" {
			return strings.Trim(f[i+1], `"`)
		}
	}
	return ""
}

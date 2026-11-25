// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"regexp"
	"slices"

	"github.com/opafra/lemano/internal/files"
)

// Why a firewall object is counted and not declared: what it says is the
// default of its chain or the shipped configuration of its zone, or is
// written by the tool that owns it, and
// declaring it would bury what the administrator set.
const (
	natChainDefault = "nat and route chains at the default policy accept"
	firewalldTable  = "rules and chains of firewalld's own table, which firewalld writes from its zones"
	zoneNotInUse    = "zones as firewalld ships them, not in use"
)

// firewallCounted says why a firewall object is counted and not declared,
// or "" when it is declared. An accept policy is the default of a nat or
// route chain (a filter chain keeps its policy declared, since an accept on
// an input chain is what a condition flags); a firewalld zone is declared
// when it is the default zone, is bound to an interface or a source, or has
// a file of its own, and a record that does not say whether it is in use is
// declared.
func firewallCounted(st map[string]any) string {
	switch str(st, "backend") {
	case "nftables":
		if str(st, "table") == "firewalld" {
			return firewalldTable
		}
		if str(st, "entry") == "policy" && str(st, "policy") == "accept" {
			if t := str(st, "chainType"); t == "nat" || t == "route" {
				return natChainDefault
			}
		}
	case "firewalld":
		if in, ok := flag(st, "zoneInUse"); ok && !in {
			return zoneNotInUse
		}
	}
	return ""
}

var (
	// firewallActions are the actions a spec can declare.
	firewallActions = []string{"accept", "drop", "reject", "limit", "return", "continue", "queue", "jump", "goto", "dnat", "snat", "masquerade", "redirect", "tproxy", "notrack"}
	// firewallProtocols are the protocols a spec can declare.
	firewallProtocols = []string{"tcp", "udp", "any", "ah", "esp", "gre", "igmp", "ipv6"}
	// portSpec is a port or a range.
	portSpec = regexp.MustCompile(`^[0-9]{1,5}(-[0-9]{1,5})?$`)
)

// declareFirewallRule declares a rule by fields: for ufw its direction or
// interfaces, protocol or application, ports, addresses and action; for
// nftables and firewalld by its direction, protocol, port, source and
// action when they say it whole, otherwise by its action and normalised
// expression. A default policy is declared by its policy and where it
// applies.
func declareFirewallRule(c *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	if !c.declareCounted && firewallCounted(st) != "" {
		return map[string]any{}, nil
	}
	spec := map[string]any{}
	setIf(spec, "backend", str(st, "backend"))
	if str(st, "entry") == "policy" {
		return declareFirewallPolicy(spec, st), nil
	}
	var notes []string
	if act := str(st, "action"); act != "" {
		if slices.Contains(firewallActions, act) {
			spec["action"] = act
		} else {
			notes = append(notes, "action "+act+" not written: a rule declares one of "+"accept, drop, reject, limit, return, jump, goto and the NAT statements")
		}
	}
	setIf(spec, "comment", str(st, "comment"))
	switch {
	case str(st, "backend") == "ufw":
		notes = append(notes, declareUfwRule(spec, st)...)
	case str(st, "direction") != "":
		declareTuple(spec, st)
	default:
		if expr := str(st, "expression"); expr != "" {
			if r := files.SecretContent([]byte(expr)); r != "" {
				notes = append(notes, "expression left out: it looks like it holds a secret: "+r)
			} else {
				spec["expression"] = expr
			}
		}
	}
	return spec, notes
}

// declareTuple writes the direction, protocol, port, source and
// destination of a rule that maps onto them.
func declareTuple(spec map[string]any, st map[string]any) {
	switch dir := str(st, "direction"); dir {
	case "in", "out":
		spec["direction"] = dir
	}
	if p := str(st, "protocol"); slices.Contains(firewallProtocols, p) {
		spec["protocol"] = p
	}
	if p := str(st, "port"); portSpec.MatchString(p) {
		spec["port"] = p
	}
	setIf(spec, "source", str(st, "source"))
	setIf(spec, "destination", str(st, "destination"))
}

// declareUfwRule writes a ufw rule by the fields of ufw's own command: the
// direction and interface, or for a routed rule the interfaces it passes
// between; the application profile or the protocol and ports; the
// addresses; and whether it logs.
func declareUfwRule(spec map[string]any, st map[string]any) (notes []string) {
	if route, _ := flag(st, "route"); route {
		spec["route"] = true
		setIf(spec, "interfaceIn", str(st, "interfaceIn"))
		setIf(spec, "interfaceOut", str(st, "interfaceOut"))
	} else {
		switch dir := str(st, "direction"); dir {
		case "in", "out":
			spec["direction"] = dir
		}
		setIf(spec, "interface", str(st, "interface"))
	}
	if app := str(st, "application"); app != "" {
		spec["application"] = app
	} else {
		if p := str(st, "protocol"); slices.Contains(firewallProtocols, p) {
			spec["protocol"] = p
		} else if p != "" {
			notes = append(notes, "protocol "+p+" not written: a rule declares tcp, udp, ah, esp, gre, igmp, ipv6 or any")
		}
		if p := str(st, "port"); portSpec.MatchString(p) {
			spec["port"] = p
		} else if p != "" {
			notes = append(notes, "port "+p+" not written: a rule declares a port or a range")
		}
	}
	if p := str(st, "sourcePort"); portSpec.MatchString(p) {
		spec["sourcePort"] = p
	}
	setIf(spec, "source", str(st, "source"))
	setIf(spec, "destination", str(st, "destination"))
	if logged, _ := flag(st, "log"); logged {
		spec["log"] = true
	}
	return notes
}

// declareFirewallPolicy declares what a chain, a direction or a zone does
// with the traffic no rule matches.
func declareFirewallPolicy(spec map[string]any, st map[string]any) map[string]any {
	setIf(spec, "policy", str(st, "policy"))
	setIf(spec, "zone", str(st, "zone"))
	switch {
	case str(st, "backend") == "ufw":
		switch str(st, "chain") {
		case "incoming":
			spec["direction"] = "in"
		case "outgoing":
			spec["direction"] = "out"
		case "routed":
			spec["direction"] = "forward"
		}
	default:
		switch str(st, "hook") {
		case "input":
			spec["direction"] = "in"
		case "output":
			spec["direction"] = "out"
		case "forward":
			spec["direction"] = "forward"
		}
	}
	return spec
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path"
	"slices"
	"strings"
)

// The states of an object in a check against a playbook.
const (
	// StateInSync: a task manages the object and would not change it.
	StateInSync = "inSync"
	// StateDrifted: a task would change the object.
	StateDrifted = "drifted"
	// StateMissing: a task wants the object and the host does not have
	// it.
	StateMissing = "missing"
	// StateForgotten: the object is on the host and meaningful, and no
	// task manages it.
	StateForgotten = "forgotten"
)

// The reasons a task is not tracked.
const (
	NotTrackedCommand     = "shell or command"
	NotTrackedUnmapped    = "module with no mapping"
	NotTrackedSkipped     = "skipped in check mode"
	NotTrackedRunsForReal = "runs for real in check mode (check_mode: false)"
	NotTrackedFailed      = "failed in check mode"
	NotTrackedNoName      = "names no object Lemano can find"
)

// Claim is an object a task manages. ID is the object's identity; for
// the kinds whose identity a task cannot spell out (Cron, FirewallRule),
// File or Comment names the objects instead.
type Claim struct {
	Kind string
	ID   string
	// File matches every Cron object whose file is File.
	File string
	// Comment matches every FirewallRule object whose comment is Comment.
	Comment string
	// Part is set when the task manages only part of the object (some
	// lines of a file).
	Part bool
	// Absent is set when the task wants the object gone.
	Absent bool
	// Optional is set for the objects a whole file holds: when the host
	// has none, nothing is missing beyond the file itself.
	Optional bool
	// Fields matches every object of Kind whose status has these values
	// (an absent field counts as empty): a firewall rule by its tuple.
	Fields map[string]string
}

// fileKinds returns the kinds whose objects a file at p holds, matched
// by their file (Sysctl: by their source).
func fileKinds(p string) []string {
	switch {
	case strings.HasPrefix(p, "/etc/cron.d/") || strings.HasPrefix(p, "/var/spool/cron/"):
		return []string{"Cron"}
	case strings.HasPrefix(path.Base(p), "authorized_keys"):
		return []string{"SshAuthorizedKey"}
	case p == "/etc/sysctl.conf" || strings.HasPrefix(p, "/etc/sysctl.d/"):
		return []string{"Sysctl"}
	case p == "/etc/nftables.conf" || p == "/etc/sysconfig/nftables.conf":
		return []string{"FirewallRule"}
	}
	return nil
}

// informational are the modules that manage nothing on the host: they
// are left out of the comparison and of coverage.
var informational = []string{
	"debug", "set_fact", "assert", "fail", "meta", "include_tasks", "import_tasks", "include_role",
	"import_role", "include_vars", "setup", "gather_facts", "stat", "ping", "pause", "wait_for",
	"wait_for_connection", "add_host", "group_by", "set_stats", "fetch", "slurp", "find", "getent",
	"package_facts", "service_facts", "command_info", "validate_argument_spec", "uri", "async_status",
}

var commandModules = []string{"shell", "command", "raw", "script", "expect"}

var packageModules = []string{"apt", "dnf", "dnf5", "yum", "package", "apk", "pacman", "zypper"}

// checkCollections are the collections whose modules a check maps, by
// their short name.
var checkCollections = []string{"ansible.builtin", "ansible.legacy", "ansible.posix", "community.general"}

// shortModule returns a module's short name, and false when it belongs to
// a collection the check does not map.
func shortModule(action string) (string, bool) {
	i := strings.LastIndex(action, ".")
	if i < 0 {
		return action, true
	}
	return action[i+1:], slices.Contains(checkCollections, action[:i])
}

// Informational reports whether a task manages nothing on the host.
func Informational(t TaskResult) bool {
	short, ok := shortModule(t.Action)
	return ok && slices.Contains(informational, short)
}

// Claims returns the objects a task manages, or why it is not tracked.
// Tasks that manage nothing and tasks skipped by their condition return
// neither: they are not part of the check.
func Claims(t TaskResult) (claims []Claim, notTracked string) {
	if Informational(t) {
		return nil, ""
	}
	short, known := shortModule(t.Action)
	switch {
	case t.RunsForReal:
		return nil, NotTrackedRunsForReal
	case t.Skipped && t.SkipReason == conditionFalse:
		return nil, ""
	case known && slices.Contains(commandModules, short):
		return nil, NotTrackedCommand
	case t.Skipped:
		return nil, NotTrackedSkipped
	case t.Failed:
		return nil, NotTrackedFailed
	case !known:
		return nil, NotTrackedUnmapped
	}
	a := t.Args
	absent := a["state"] == "absent"
	file := func(p string, part bool) []Claim {
		if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
			return nil
		}
		p = path.Clean(p)
		c := []Claim{{Kind: "File", ID: p, Part: part, Absent: absent && !part}}
		if strings.HasPrefix(p, "/etc/sudoers.d/") || p == "/etc/sudoers" {
			c = append(c, Claim{Kind: "SudoRule", ID: p, Part: part, Absent: absent && !part})
		}
		if !part {
			// A task that writes a whole file manages what the file
			// holds: the entries of a cron file, the keys of an
			// authorized_keys file, the settings of a sysctl file.
			for _, k := range fileKinds(p) {
				c = append(c, Claim{Kind: k, File: p, Absent: absent, Optional: true})
			}
		}
		return c
	}
	switch {
	case slices.Contains(packageModules, short):
		for _, n := range splitNames(a["name"]) {
			if strings.ContainsAny(n, "/:") || strings.HasPrefix(n, "@") {
				continue // a package file, a URL or a group
			}
			if i := strings.IndexAny(n, "=<>"); i > 0 {
				n = n[:i]
			}
			claims = append(claims, Claim{Kind: "Package", ID: n, Absent: absent})
		}
	case short == "copy" || short == "template":
		claims = file(a["dest"], false)
	case short == "file":
		claims = file(firstOf(a, "path", "dest", "name"), false)
	case short == "lineinfile" || short == "blockinfile" || short == "ini_file" || short == "replace":
		claims = file(firstOf(a, "path", "dest", "name"), true)
	case short == "service" || short == "systemd" || short == "systemd_service":
		if n := strings.TrimSuffix(a["name"], ".service"); n != "" && !strings.Contains(n, "/") {
			claims = []Claim{{Kind: "Service", ID: n}}
		}
	case short == "user":
		if n := a["name"]; n != "" {
			claims = []Claim{{Kind: "User", ID: n, Absent: absent}}
		}
	case short == "group":
		if n := a["name"]; n != "" {
			claims = []Claim{{Kind: "Group", ID: n, Absent: absent}}
		}
	case short == "authorized_key":
		if a["user"] != "" {
			for _, fp := range splitNames(a["fingerprint"]) {
				claims = append(claims, Claim{Kind: "SshAuthorizedKey", ID: a["user"] + "/" + fp, Absent: absent})
			}
		}
	case short == "cron":
		claims = cronClaims(a)
	case short == "ufw" || short == "firewalld" || short == "iptables":
		switch c := a["comment"]; {
		case short == "ufw" && a["state"] != "":
			// Whether ufw is on: the line of ufw's own file that holds it.
			claims = []Claim{{Kind: "File", ID: ufwConf, Part: true}}
		case c != "":
			claims = []Claim{{Kind: "FirewallRule", Comment: c, Absent: absent}}
		case short == "ufw" && firstOf(a, "default", "policy") != "":
			claims = ufwPolicyClaims(a)
		case short == "ufw":
			claims = ufwClaims(a)
		case short == "firewalld":
			claims = firewalldClaims(a)
		}
	case short == "sysctl":
		if n := a["name"]; n != "" {
			claims = []Claim{{Kind: "Sysctl", ID: n, Absent: absent}}
		}
		if f := a["sysctl_file"]; f != "" {
			claims = append(claims, file(f, true)...)
		}
	case short == "git":
		if p := a["dest"]; strings.HasPrefix(p, "/") {
			claims = []Claim{{Kind: "Checkout", ID: path.Clean(p), Absent: absent}}
		}
	case short == "mount" && a["fstype"] == "swap":
		// A swap line has no mount point: it is named by what it holds.
		if s := a["src"]; s != "" {
			if strings.HasPrefix(s, "/") {
				s = path.Clean(s)
			}
			claims = []Claim{{Kind: "Swap", ID: s, Absent: absent}}
		}
	case short == "mount":
		if p := firstOf(a, "path", "name"); strings.HasPrefix(p, "/") {
			claims = []Claim{{Kind: "Mount", ID: path.Clean(p), Absent: absent}}
		}
	default:
		return nil, NotTrackedUnmapped
	}
	if len(claims) == 0 {
		return nil, NotTrackedNoName
	}
	return claims, ""
}

// ufwActions maps the rule argument of a ufw task to the action Lemano
// records.
var ufwActions = map[string]string{"allow": "accept", "deny": "drop", "reject": "reject", "limit": "limit"}

// ufwClaims maps a ufw task that adds a rule to the rules of ufw with
// the same tuple: direction, protocol, port, source and destination. ufw
// adds a rule to both address families, so the claim matches both.
func ufwClaims(a map[string]string) []Claim {
	action, ok := ufwActions[a["rule"]]
	if !ok {
		return nil
	}
	dir := "in"
	switch a["direction"] {
	case "out", "outgoing":
		dir = "out"
	case "routed":
		dir = "forward"
	}
	proto := a["proto"]
	if proto == "" {
		proto = "any"
	}
	port := strings.ReplaceAll(firstOf(a, "to_port", "port"), ":", "-")
	if proto == "any" && port == "" {
		proto = ""
	}
	anyAddr := func(s string) string {
		if s == "any" || s == "0.0.0.0/0" || s == "::/0" {
			return ""
		}
		return s
	}
	if isTrue(a["route"]) {
		dir = "forward"
	}
	absent := isTrue(a["delete"])
	fields := map[string]string{
		"backend": "ufw", "entry": "rule", "action": action, "direction": dir, "protocol": proto, "port": port,
		"source": anyAddr(firstOf(a, "from_ip", "src")), "destination": anyAddr(a["to_ip"]),
	}
	if name := a["name"]; name != "" {
		// An application profile names the ports: the rule is matched
		// by its profile instead.
		delete(fields, "protocol")
		delete(fields, "port")
		fields["profile"] = name
	}
	return []Claim{{Kind: "FirewallRule", Absent: absent, Fields: fields}}
}

// ufwPolicyClaims maps a ufw task that sets a default policy to ufw's
// policy of that direction.
func ufwPolicyClaims(a map[string]string) []Claim {
	pol, ok := ufwActions[firstOf(a, "default", "policy")]
	if !ok {
		return nil
	}
	chain := "incoming"
	switch a["direction"] {
	case "out", "outgoing":
		chain = "outgoing"
	case "routed":
		chain = "routed"
	}
	return []Claim{{Kind: "FirewallRule", Fields: map[string]string{"backend": "ufw", "entry": "policy", "chain": chain, "policy": pol}}}
}

func isTrue(s string) bool { return s == "true" || s == "yes" || s == "True" }

// firewalldClaims maps a firewalld task to the entry of its zone it
// manages: a service, a port or a rich rule, as firewall-cmd lists them.
// A task without a zone uses the default zone, public unless the host
// changed it.
func firewalldClaims(a map[string]string) []Claim {
	zone := a["zone"]
	if zone == "" {
		zone = "public"
	}
	var expr string
	switch {
	case a["service"] != "":
		expr = "service " + a["service"]
	case a["port"] != "":
		expr = "port " + a["port"]
	case a["rich_rule"] != "":
		expr = "rich-rule " + a["rich_rule"]
	default:
		return nil
	}
	absent := a["state"] == "disabled" || a["state"] == "absent"
	return []Claim{{Kind: "FirewallRule", Absent: absent, Fields: map[string]string{
		"backend": "firewalld", "entry": "rule", "zone": zone, "expression": expr,
	}}, {Kind: "File", ID: zoneFile(zone), Part: true}} // the zone's file holds the entry
}

// conditionFalse is the skip reason Ansible gives a task whose when
// condition is false.
const conditionFalse = "Conditional result was False"

// cronClaims maps a cron task: an entry of a file of /etc/cron.d, else of
// the user's crontab. The task's entry cannot be told apart from the
// file's other entries, so the file's entries are managed in part.
func cronClaims(a map[string]string) []Claim {
	f := a["cron_file"]
	switch {
	case f != "" && !strings.HasPrefix(f, "/"):
		f = "/etc/cron.d/" + f
	case f == "":
		u := a["user"]
		if u == "" {
			u = "root"
		}
		return []Claim{
			{Kind: "Cron", File: "/var/spool/cron/crontabs/" + u, Part: true},
			{Kind: "Cron", File: "/var/spool/cron/" + u, Part: true},
		}
	}
	f = path.Clean(f)
	return []Claim{{Kind: "Cron", File: f, Part: true}, {Kind: "File", ID: f, Part: true}}
}

func firstOf(a map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := a[k]; v != "" {
			return v
		}
	}
	return ""
}

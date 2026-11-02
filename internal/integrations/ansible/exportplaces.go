// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// The roles an export gives an order of its own: what the package manager
// reads comes before the packages, and what can cut the connection the
// play runs on comes last.
const (
	rolePackageSources = "package_sources"
	roleSSHServer      = "ssh_server"
	roleFirewall       = "firewall"
)

// The handlers of those roles.
const (
	notifyRefreshCache = "Refresh the package cache"
	notifySSHServer    = "Apply the SSH server's configuration"
	notifyReloadUfw    = "Reload ufw"
	notifySysctl       = "Apply the kernel settings"
)

// isPackageSource reports whether a file is one the package manager reads
// to find packages: its sources, their keys, its settings (a proxy, a
// pin).
func isPackageSource(p string) bool {
	if p == "/etc/yum.conf" {
		return true
	}
	for _, d := range []string{"/etc/apt/", "/etc/yum.repos.d/", "/etc/dnf/", "/etc/yum/", "/etc/pki/rpm-gpg/", "/usr/share/keyrings/"} {
		if strings.HasPrefix(p, d) {
			return true
		}
	}
	return false
}

// isSSHConfig reports whether a file is read by sshd itself, which can
// test it before it is put in place.
func isSSHConfig(p string) bool {
	return p == "/etc/ssh/sshd_config" || strings.HasPrefix(p, "/etc/ssh/sshd_config.d/")
}

// sshUnit reports whether a service is the SSH server: the Debian family
// names its unit ssh, the RHEL family sshd.
func sshUnit(unit string) bool {
	u := strings.TrimSuffix(unit, ".service")
	return u == "ssh" || u == "sshd"
}

// isSSHSocketFile reports whether a file written on the host defines or
// overrides the socket of the SSH server: the unit itself or a drop-in.
// No Service object holds it (sockets are not read as services), so the
// files of the folder of local units cannot be left to the services.
func isSSHSocketFile(p string) bool {
	for _, u := range []string{"ssh.socket", "sshd.socket"} {
		if p == localUnits+u || strings.HasPrefix(p, localUnits+u+".d/") {
			return true
		}
	}
	return false
}

// isSSHServerFile reports whether a file decides what the SSH server
// listens on: its configuration, its socket, or a drop-in of its service.
func isSSHServerFile(p string) bool {
	if isSSHConfig(p) || isSSHSocketFile(p) {
		return true
	}
	for _, d := range []string{"ssh.service.d/", "sshd.service.d/"} {
		if strings.HasPrefix(p, localUnits+d) {
			return true
		}
	}
	return false
}

// isFirewallFile reports whether a file is a firewall's own configuration.
func isFirewallFile(p string) bool {
	return strings.HasPrefix(p, "/etc/ufw/") || p == "/etc/default/ufw" ||
		strings.HasPrefix(p, "/etc/firewalld/") || slices.Contains(nftablesFiles, p)
}

// reloadsUfw reports whether ufw must reload to take a file into account.
func reloadsUfw(p string) bool {
	return strings.HasPrefix(p, "/etc/ufw/") || p == "/etc/default/ufw"
}

// localDiskSource reports whether what an fstab line mounts names a disk
// of this machine: a UUID or a label is its identity, and written on
// another machine it names nothing there. A network file system, tmpfs or
// a bind mount names no disk.
func localDiskSource(device string) bool {
	for _, p := range []string{"UUID=", "LABEL=", "PARTUUID=", "PARTLABEL=", "ID=", "/dev/"} {
		if strings.HasPrefix(device, p) {
			return true
		}
	}
	return false
}

// bootMounts are the file systems a machine boots from: every machine has
// its own, made when it was installed.
var bootMounts = []string{"/", "/boot", "/boot/efi", "/efi"}

// regularIDMin is where the ordinary accounts' IDs start, UID_MIN and
// GID_MIN of login.defs by default; regularIDMax where they end. An ID
// outside the range is the distribution's to assign.
const (
	regularIDMin = 1000
	regularIDMax = 60000
)

// systemGroup reports whether a group's ID is in the system range.
func systemGroup(gid int) bool { return gid < regularIDMin || gid > regularIDMax }

// packageTrees hold what packages install: a program there that a unit
// runs is taken for a package's, since Lemano does not read them.
var packageTrees = []string{"/usr/bin/", "/usr/sbin/", "/bin/", "/sbin/", "/usr/lib/", "/usr/lib64/", "/lib/", "/lib64/", "/usr/libexec/", "/usr/share/"}

// unitExecs returns the absolute paths of the programs a unit file or
// drop-in starts, in order, without repeats. A program named by a
// variable or a relative name is not returned.
func unitExecs(unit []byte) []string {
	var out []string
	for _, line := range strings.Split(string(unit), "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "ExecStart", "ExecStartPre", "ExecStartPost", "ExecCondition", "ExecReload", "ExecStop", "ExecStopPost":
		default:
			continue
		}
		// The prefixes systemd allows before the program (systemd.service(5)).
		fields := strings.Fields(strings.TrimLeft(strings.TrimSpace(val), "@-:+!|"))
		if len(fields) == 0 {
			continue
		}
		p := strings.Trim(fields[0], `"'`)
		if strings.HasPrefix(p, "/") && !strings.ContainsAny(p, "$%") && !slices.Contains(out, path.Clean(p)) {
			out = append(out, path.Clean(p))
		}
	}
	return out
}

// sshPorts returns the ports the SSH server listens on, and whether a
// connection from the host itself, over IPv4 on the loopback, reaches
// every one of them. A port is reached when a wildcard IPv4 address names
// it, or a wildcard IPv6 address does on a socket that is not IPv6-only:
// an IPv6 wildcard of an IPv6-only socket does not accept IPv4. An address
// of one interface does not reach the loopback.
func sshPorts(f *v1alpha1.Facts) (ports []int, everywhere bool) {
	if f == nil || f.SSH == nil {
		return nil, false
	}
	for _, s := range f.SSH.Effective["port"] {
		if n, err := strconv.Atoi(s); err == nil && !slices.Contains(ports, n) {
			ports = append(ports, n)
		}
	}
	addrs := f.SSH.Effective["listenaddress"]
	if len(addrs) == 0 {
		return ports, true
	}
	v6Only := slices.Contains(f.SSH.Effective["socketbindipv6only"], "ipv6-only")
	everywhere = true
	for _, p := range ports {
		suffix := ":" + strconv.Itoa(p)
		reached := slices.Contains(addrs, "0.0.0.0"+suffix) || !v6Only && slices.Contains(addrs, "[::]"+suffix)
		everywhere = everywhere && reached
	}
	return ports, everywhere
}

// ufwRuleLetsIn reports whether the rules of a list let a port in. A rule
// by application profile, a port range and a rule for every port are taken
// to: a profile's ports are not in Lemano's records.
func ufwRuleLetsIn(rules []any, port int) bool {
	for _, r := range rules {
		m, _ := r.(map[string]any)
		if m == nil || m["rule"] != "allow" && m["rule"] != "limit" || m["direction"] == "out" || m["route"] == true {
			continue
		}
		if m["name"] != nil {
			return true
		}
		p, _ := m["port"].(string)
		if p == "" || strings.ContainsAny(p, ":,") || p == strconv.Itoa(port) {
			return true
		}
	}
	return false
}

// sourceKeys returns the absolute paths of the keys that a package source
// file names, one-line (a signed-by option in brackets) or in its
// Signed-By field, without repeats.
func sourceKeys(src []byte) []string {
	var out []string
	add := func(s string) {
		for _, w := range strings.FieldsFunc(s, func(r rune) bool { return r == ' ' || r == '\t' || r == ',' }) {
			if strings.HasPrefix(w, "/") && !strings.Contains(w, "..") && !slices.Contains(out, w) {
				out = append(out, w)
			}
		}
	}
	field := false
	for _, line := range strings.Split(string(src), "\n") {
		low := strings.ToLower(line)
		switch {
		case strings.HasPrefix(low, "signed-by:"):
			field = true
			add(line[len("signed-by:"):])
			continue
		case field && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")):
			add(line)
			continue
		}
		field = false
		if k := strings.Index(low, "signed-by="); k >= 0 {
			v := line[k+len("signed-by="):]
			if e := strings.IndexAny(v, "] \t"); e >= 0 {
				v = v[:e]
			}
			add(v)
		}
	}
	return out
}

// inKeyringFolder reports whether a path is a file directly in
// /usr/share/keyrings/, the one place outside /etc where the File kind
// reads the signing keys that a source names and no package owns.
func inKeyringFolder(p string) bool {
	rest, ok := strings.CutPrefix(p, "/usr/share/keyrings/")
	return ok && rest != "" && !strings.Contains(rest, "/")
}

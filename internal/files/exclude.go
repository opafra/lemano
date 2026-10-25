// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package files

import (
	"path"
	"slices"
	"strings"
)

// ExclusionsVersion is the version of the shipped exclusion list. It
// changes whenever the list changes.
const ExclusionsVersion = 2

// EtcRoot is the directory the shipped exclusion patterns are relative to.
const EtcRoot = "/etc"

// Exclusions is the shipped list of generated files under /etc, in the
// syntax of a .gitignore file placed in /etc: a pattern without a slash
// matches a file or directory name at any depth; a pattern with a slash
// (a leading one included) matches a path relative to /etc. "*", "?" and
// "[...]" match within one path element. A matching directory excludes
// everything below it.
var Exclusions = []string{
	// Old versions of files and editor backups and swap files.
	"*.old", "*~", ".*.sw?", ".sw?", "#*#", "DEADJOE", "*.swp",
	// State that mount(8), the dynamic linker, prelink and the clock keep.
	"blkid.tab", "blkid.tab.old", "ld.so.cache", "prelink.cache",
	"mtab", "mtab.fuselock", "adjtime", "fake-hwclock.data",
	// Locks and runtime markers.
	"nologin", ".pwd.lock", "*.LOCK", ".initctl", "network/run",
	// Generated databases and caches.
	"udev/hwdb.bin", "lvm/cache", "lvm/archive", "apparmor.d/cache/*",
	"X11/xdm/authdir/authfiles/*", "ntp.conf.dhcp",
	"webmin/fsdump/*.status", "webmin/webmin/oscache",
	"init.d/.depend.*",
	// Supervision state of runit services.
	"service/*/supervise/*", "service/*/log/supervise/*",
	"sv/*/supervise/*", "sv/*/log/supervise/*",
	// Compiled Emacs Lisp and Python files.
	"*.elc", "*.pyc", "*.pyo",
	// Files that services rewrite as they run.
	"openvpn/openvpn-status.log",
	"cups/subscriptions.conf", "cups/subscriptions.conf.O",
	"cups/printers.conf", "cups/printers.conf.O", "/cups/certs",
	"check_mk/logwatch.state",
	"/random-seed", "/random.seed", "/mail/statistics",
	"/utmpx", "/wtmpx", "/dumpdates", "/svc/volatile",
	"*.log",
	// Version-control repositories kept in /etc.
	".git", ".etckeeper", ".hg", ".bzr",
	// The machine's identity: tracked only as a keyed fact, never as a
	// file whose content would hold the raw machine ID.
	"/machine-id",
}

// IdentityFiles are the files outside /etc that hold the raw machine ID
// or boot ID. They are never recorded, whatever path a target adds to
// discovery: the identity is tracked only as a keyed fact.
var IdentityFiles = []string{
	"/var/lib/dbus/machine-id", "/run/machine-id",
	"/proc/sys/kernel/random/boot_id",
}

// Excluder decides which paths discovery leaves out: the shipped list
// under /etc and a target's own exclusions anywhere.
type Excluder struct {
	shipped []pattern
	target  []string
}

type pattern struct {
	parts    []string
	anchored bool
}

// NewExcluder returns an Excluder for the shipped list and the target's
// excludePaths: absolute paths or patterns ("*" within one element). A
// target path that matches a directory excludes everything below it.
func NewExcluder(targetExcludes []string) *Excluder {
	// The files of the machine's identity are left out like a path the
	// target excludes, whatever the target says.
	e := &Excluder{target: append(slices.Clone(targetExcludes), IdentityFiles...)}
	for _, p := range Exclusions {
		e.shipped = append(e.shipped, parsePattern(p))
	}
	return e
}

func parsePattern(p string) pattern {
	anchored := strings.Contains(strings.TrimSuffix(p, "/"), "/")
	p = strings.Trim(p, "/")
	return pattern{parts: strings.Split(p, "/"), anchored: anchored}
}

// Excluded reports whether path p is left out.
func (e *Excluder) Excluded(p string) bool {
	p = path.Clean(p)
	if MatchPaths(e.target, p) {
		return true
	}
	rel, ok := strings.CutPrefix(p, EtcRoot+"/")
	if !ok {
		return false
	}
	elems := strings.Split(rel, "/")
	for _, pat := range e.shipped {
		if pat.anchored {
			if matchPrefix(pat.parts, elems) {
				return true
			}
			continue
		}
		for _, el := range elems {
			if ok, _ := path.Match(pat.parts[0], el); ok {
				return true
			}
		}
	}
	return false
}

// MatchPaths reports whether path p is one of paths, or lies below one of
// them. paths are absolute paths or patterns, where "*", "?" and "[...]"
// match within one path element, as a target's excludePaths and
// contentExcludePaths are written.
func MatchPaths(paths []string, p string) bool {
	elems := strings.Split(strings.Trim(path.Clean(p), "/"), "/")
	for _, t := range paths {
		if matchPrefix(strings.Split(strings.Trim(path.Clean(t), "/"), "/"), elems) {
			return true
		}
	}
	return false
}

// matchPrefix reports whether the pattern's elements match the first
// elements of the path, so that a matching directory covers its content.
func matchPrefix(pat, elems []string) bool {
	if len(pat) > len(elems) {
		return false
	}
	for i, p := range pat {
		if ok, _ := path.Match(p, elems[i]); !ok {
			return false
		}
	}
	return true
}

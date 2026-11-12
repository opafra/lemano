// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
	"strconv"
	"strings"

	"github.com/opafra/lemano/internal/dnfhistory"
)

// dnf's history database and its write-ahead log, on the RHEL family
// (dnf 4). The engine fetches both as data (DataScript), never as files
// to store.
const (
	DnfHistoryPath = "/var/lib/dnf/history.sqlite"
	DnfHistoryWAL  = DnfHistoryPath + "-wal"
)

// DnfHistoryPaths are the files DataScript fetches for dnf's history.
var DnfHistoryPaths = []string{DnfHistoryPath, DnfHistoryWAL}

// PackageKind is the kind whose manual and origin fields dnf's history
// gives on the RHEL family.
const PackageKind = "Package"

// The reasons a Package's manual or origin field is unavailable on the RHEL
// family. The kind gives ReasonNeedsDnf: the field is only known to dnf's
// history, which the engine reads. The engine replaces it with the field read
// from the history, or with one of the other two reasons.
const (
	// ReasonNoDnfHistory: the host has no history database, so nothing
	// records why a package is installed.
	ReasonNoDnfHistory = "NoDnfHistory"
	// ReasonDnfHistoryNotRead: the database could not be read in this
	// pass; the pass's errors say why.
	ReasonDnfHistoryNotRead = "DnfHistoryNotRead"
)

// historyFields are the Package fields dnf's history gives.
var historyFields = []string{"manual", "origin", "installedWithSystem", "firstInstalled"}

// NeedsDnfHistory reports whether the document has Package objects with a
// field that only dnf's history can give.
func NeedsDnfHistory(doc *Document) bool {
	if doc.Coverage.Failed(PackageKind) {
		return false
	}
	for _, o := range doc.Objects {
		if o.Kind != PackageKind {
			continue
		}
		for _, f := range historyFields {
			if unavailable(o.Status, f) == ReasonNeedsDnf {
				return true
			}
		}
	}
	return false
}

// ApplyDnfHistory fills in the manual, origin and installedWithSystem
// fields of those Package objects from h. A package counts as
// installed by hand when dnf's reason for it is user or unknown,
// as dnf's own list of user-installed packages counts it; it came
// with the system when the history's first transaction installed
// it. Its origin is the repository dnf recorded for the installed
// version (a repository ID, @System or @commandline), or "local"
// when no transaction names that version: it was installed with
// rpm directly. With h nil, the fields stay unavailable with reason
// instead.
func ApplyDnfHistory(doc *Document, h *dnfhistory.History, reason string) {
	for i := range doc.Objects {
		o := &doc.Objects[i]
		if o.Kind != PackageKind {
			continue
		}
		arch, _ := o.Status["arch"].(string)
		// A package of another architecture than the host's is named
		// name.arch.
		name := strings.TrimSuffix(o.ID, "."+arch)
		for _, field := range historyFields {
			if unavailable(o.Status, field) != ReasonNeedsDnf {
				continue
			}
			if h == nil {
				setUnavailable(o.Status, field, reason)
				continue
			}
			switch field {
			case "manual":
				o.Status["manual"] = h.Reason(dnfhistory.Package{Name: name, Arch: arch}).Manual()
				setUnavailable(o.Status, field, "")
			case "installedWithSystem":
				o.Status["installedWithSystem"] = h.InstalledWithSystem(dnfhistory.Package{Name: name, Arch: arch})
				setUnavailable(o.Status, field, "")
			case "firstInstalled":
				// The first transaction that installed it: an upgrade
				// does not move it, as rpm's install time does.
				if t, ok := h.FirstInstalled(dnfhistory.Package{Name: name, Arch: arch}); ok {
					o.Status["firstInstalled"] = t.Unix()
					o.Status["firstInstalledFrom"] = "dnfHistory"
				}
				setUnavailable(o.Status, field, "")
			case "origin":
				version, _ := o.Status["version"].(string)
				n, ok := parseNEVRA(name, arch, version)
				if !ok {
					setUnavailable(o.Status, field, ReasonDnfHistoryNotRead)
					continue
				}
				repo, _ := h.Repo(n)
				if repo == "" {
					repo = "local"
				}
				o.Status["origin"] = repo
				setUnavailable(o.Status, field, "")
			}
		}
	}
}

// parseNEVRA names an installed version from a Package's name,
// architecture and version, which rpm gives as "[epoch:]version-release".
// A version without an epoch has the epoch 0, as dnf's history keeps it.
func parseNEVRA(name, arch, evr string) (dnfhistory.NEVRA, bool) {
	n := dnfhistory.NEVRA{Package: dnfhistory.Package{Name: name, Arch: arch}}
	if epoch, rest, found := strings.Cut(evr, ":"); found {
		e, err := strconv.ParseInt(epoch, 10, 64)
		if err != nil {
			return n, false
		}
		n.Epoch, evr = e, rest
	}
	i := strings.LastIndexByte(evr, '-')
	if i <= 0 || i == len(evr)-1 {
		return n, false
	}
	n.Version, n.Release = evr[:i], evr[i+1:]
	return n, true
}

// unavailable returns the reason a status gives for a field it does not
// have, or "".
func unavailable(st map[string]any, field string) string {
	u, _ := st["unavailable"].(map[string]any)
	r, _ := u[field].(string)
	return r
}

// setUnavailable sets the reason for a field, or removes it when reason
// is "", leaving no empty unavailable object behind.
func setUnavailable(st map[string]any, field, reason string) {
	u, _ := st["unavailable"].(map[string]any)
	if reason == "" {
		delete(u, field)
		if len(u) == 0 {
			delete(st, "unavailable")
		}
		return
	}
	if u == nil {
		u = map[string]any{}
		st["unavailable"] = u
	}
	u[field] = reason
}

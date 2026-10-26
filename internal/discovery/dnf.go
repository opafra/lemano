// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package discovery

import (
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

// PackageKind is the kind whose manual field dnf's history gives on the
// RHEL family.
const PackageKind = "Package"

// The reasons a Package's manual field is unavailable on the RHEL family.
// The kind gives ReasonNeedsDnf: the field is only known to dnf, which it
// does not run. The engine replaces it with the field read from dnf's
// history, or with one of the other two reasons.
const (
	// ReasonNoDnfHistory: the host has no history database, so nothing
	// records why a package is installed.
	ReasonNoDnfHistory = "NoDnfHistory"
	// ReasonDnfHistoryNotRead: the database could not be read in this
	// pass; the pass's errors say why.
	ReasonDnfHistoryNotRead = "DnfHistoryNotRead"
)

// NeedsDnfHistory reports whether the document has Package objects whose
// manual field only dnf's history can give.
func NeedsDnfHistory(doc *Document) bool {
	if doc.Coverage.Failed(PackageKind) {
		return false
	}
	for _, o := range doc.Objects {
		if o.Kind == PackageKind && unavailable(o.Status, "manual") == ReasonNeedsDnf {
			return true
		}
	}
	return false
}

// ApplyDnfHistory fills in the manual field of those Package objects from
// h: a package counts as installed by hand when dnf's reason for it is
// user or unknown, as dnf's own list of user-installed packages counts it.
// With h nil, the field stays unavailable with reason instead.
func ApplyDnfHistory(doc *Document, h *dnfhistory.History, reason string) {
	for i := range doc.Objects {
		o := &doc.Objects[i]
		if o.Kind != PackageKind || unavailable(o.Status, "manual") != ReasonNeedsDnf {
			continue
		}
		if h == nil {
			setUnavailable(o.Status, "manual", reason)
			continue
		}
		arch, _ := o.Status["arch"].(string)
		// A package of another architecture than the host's is named
		// name.arch.
		name := strings.TrimSuffix(o.ID, "."+arch)
		o.Status["manual"] = h.Reason(dnfhistory.Package{Name: name, Arch: arch}).Manual()
		setUnavailable(o.Status, "manual", "")
	}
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

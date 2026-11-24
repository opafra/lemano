// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
)

// A state lists the objects that define the server and counts the rest.
// Every rule below reads recorded fields only, so the same generation is
// always listed the same way, and none hides an object that differs from
// the baseline or that has a condition.

// countingRules say in words which objects of a kind are counted, not
// listed. A kind without a rule lists every object.
var countingRules = map[string]string{
	"Sysctl":  "no file under /etc, /run or /usr/local/lib sets them, and they are at the value the system's own files set or have not changed since the first generation",
	"Package": "installed with the system, or only as dependencies of others",
	"File":    "directories, files that match the package they belong to, and links and files that package and system tools generate",
	"Service": "static, disabled or idle units that are not running, not failed and defined by the vendor",
	"User":    "system accounts with no login shell and no password",
	"Group":   "system groups without members",
}

// lister decides which objects of one generation are listed.
type lister struct {
	e *Engine
	g store.Generation
	// states holds the state of each object against the baseline; nil
	// when the target has none.
	states map[string]string
	// first is the first generation of the target, nil when g is it.
	first *store.Generation
}

// newLister prepares the decisions for generation g of target name.
func (e *Engine) newLister(ctx context.Context, name string, g store.Generation) (*lister, error) {
	l := &lister{e: e, g: g}
	_, base, err := e.baseline(ctx, name)
	switch {
	case err == nil:
		if l.states, err = e.baselineStates(ctx, base, g); err != nil {
			return nil, err
		}
	case !errors.Is(err, store.ErrNotFound):
		return nil, err
	}
	if g.Seq > 0 {
		first, err := e.store.Generation(ctx, name, 0)
		switch {
		case err == nil:
			l.first = &first
		case !errors.Is(err, store.ErrNotFound):
			return nil, err
		}
	}
	return l, nil
}

// missing counts the baseline's objects that the generation lacks, of
// the kind or of every kind when kind is empty.
func (l *lister) missing(kind string) int {
	n := 0
	for key, st := range l.states {
		if st != v1alpha1.ObjectMissing {
			continue
		}
		if k, _, _ := strings.Cut(key, "/"); kind == "" || k == kind {
			n++
		}
	}
	return n
}

// listed reports whether the object is listed. status is the object's
// whole status, item its kind, identity, conditions and problems.
func (l *lister) listed(ctx context.Context, item v1alpha1.ObjectItem, status map[string]any) (bool, error) {
	if len(item.Conditions) > 0 || len(item.Problems) > 0 {
		return true, nil
	}
	key := objectKey(item.Kind, item.ID)
	if st := l.states[key]; st == v1alpha1.ObjectChanged || st == v1alpha1.ObjectAdded {
		return true, nil
	}
	switch item.Kind {
	case "Sysctl":
		return l.sysctlListed(ctx, key, status)
	case "Package":
		return packageListed(status), nil
	case "File":
		return fileListed(item.ID, status), nil
	case "Service":
		return serviceListed(status), nil
	case "User":
		return userListed(status), nil
	case "Group":
		return groupListed(status), nil
	}
	return true, nil
}

// adminSysctlDirs are the places an administrator's kernel settings are
// kept; the system's own are under /usr/lib and /lib.
var adminSysctlDirs = []string{"/etc/", "/run/", "/usr/local/lib/"}

// sysctlListed lists a parameter a file of the administrator sets, one
// that is not at the value the files set, and one with no file behind it
// whose value changed since the first generation. A parameter changed
// before the first generation looks like a default.
func (l *lister) sysctlListed(ctx context.Context, key string, status map[string]any) (bool, error) {
	live, hasLive := status["live"].(string)
	persisted, hasPersisted := status["persisted"].(string)
	sources, _ := status["sources"].([]any)
	for _, f := range sources {
		m, _ := f.(map[string]any)
		file, _ := m["file"].(string)
		if slices.ContainsFunc(adminSysctlDirs, func(d string) bool { return strings.HasPrefix(file, d) }) {
			return true, nil
		}
	}
	if hasLive && hasPersisted && words(live) != words(persisted) {
		return true, nil
	}
	if len(sources) > 0 || !hasLive || l.first == nil {
		return false, nil
	}
	h0, ok := l.first.Objects[key]
	if !ok || h0 == l.g.Objects[key] {
		return false, nil
	}
	before, err := l.e.objectStatus(ctx, key, h0)
	if err != nil {
		return false, err
	}
	was, ok := before["live"].(string)
	return ok && words(was) != words(live), nil
}

// words normalises the white space of a kernel value, which a file writes
// with spaces and the kernel reports with tabs.
func words(s string) string { return strings.Join(strings.Fields(s), " ") }

// packageListed lists a package installed by hand and not with the
// system, a held one, and one that is not in the installed state.
func packageListed(status map[string]any) bool {
	manual, _ := status["manual"].(bool)
	withSystem, _ := status["installedWithSystem"].(bool)
	held, _ := status["held"].(bool)
	state, hasState := status["state"].(string)
	return manual && !withSystem || held || hasState && state != "installed"
}

// fileListed lists a file that differs from its package or that no
// package owns, unless it lies in a place package and system tools fill,
// and a file the target adds. A directory is counted: what it holds
// carries the definition. A package file the package manager could not
// check is listed, for it cannot be said to match.
func fileListed(id string, status map[string]any) bool {
	if added, _ := status[files.AddedField].(bool); added {
		return true
	}
	typ, _ := status[files.TypeField].(string)
	if typ == "dir" {
		return false
	}
	if ownership, _ := status["ownership"].(string); ownership == "package" {
		modified, checked := status["packageModified"].(bool)
		return modified || !checked || typ == "missing"
	}
	return !files.IsGenerated(id, typ)
}

// serviceListed lists a unit that is enabled, running or failed, or that
// a file under /etc defines or changes.
func serviceListed(status map[string]any) bool {
	if st, _ := status["unitFileState"].(string); strings.HasPrefix(st, "enabled") {
		return true
	}
	switch st, _ := status["activeState"].(string); st {
	case "active", "activating", "reloading", "failed", "deactivating", "maintenance":
		return true
	}
	if p, _ := status["fragmentPath"].(string); strings.HasPrefix(p, "/etc/") {
		return true
	}
	drops, _ := status["dropIns"].([]any)
	return slices.ContainsFunc(drops, func(d any) bool {
		p, _ := d.(string)
		return strings.HasPrefix(p, "/etc/")
	})
}

// userListed lists an ordinary account, and a system account that can
// log in or has a password.
func userListed(status map[string]any) bool {
	if system, _ := status["system"].(bool); !system {
		return true
	}
	if hasPassword, _ := status["hasPassword"].(bool); hasPassword {
		return true
	}
	if empty, _ := status["emptyPassword"].(bool); empty {
		return true
	}
	shell, _ := status["shell"].(string)
	switch path.Base(shell) {
	case "nologin", "false":
		return false
	}
	return true
}

// ordinary accounts have the IDs login.defs gives them by default. The
// group object does not record the range, so the default decides.
const (
	ordinaryIDMin = 1000
	ordinaryIDMax = 60000
)

// groupListed lists an ordinary group, and a system group that has
// members.
func groupListed(status map[string]any) bool {
	if members, _ := status["members"].([]any); len(members) > 0 {
		return true
	}
	gid, ok := number(status["gid"])
	return !ok || gid >= ordinaryIDMin && gid <= ordinaryIDMax
}

// number reads a whole number of a decoded status.
func number(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case float64:
		return int64(n), true
	}
	return 0, false
}

// summaryCount counts the listed and the counted objects of one kind.
type summaryCount struct{ listed, counted int }

// buildSummary returns the summary of a listing: one entry for each kind
// that has objects, with its rule when some are counted.
func buildSummary(counts map[string]*summaryCount, missing int, all string) *v1alpha1.StateSummary {
	s := &v1alpha1.StateSummary{Kinds: []v1alpha1.KindSummary{}, MissingFromBaseline: missing, All: all}
	for _, kind := range slices.Sorted(maps.Keys(counts)) {
		c := counts[kind]
		ks := v1alpha1.KindSummary{Kind: kind, Listed: c.listed, Counted: c.counted}
		if c.counted > 0 {
			ks.Rule = countingRules[kind]
		}
		s.Kinds = append(s.Kinds, ks)
	}
	return s
}

// The fields a default state leaves out of a status: the engine's own
// bookkeeping of a file, and the order systemd starts services in.
var internalFields = map[string][]string{
	"File":    {files.SHA256MacField, files.ContentHashField, files.ContentField},
	"Service": {"after", "before"},
}

// A false value says something where its absence cannot: the check of a
// file against its package and the password flags need root and are
// absent when it was not there.
var keepFalse = map[string][]string{
	"File": {"packageModified"},
	"User": {"locked", "hasPassword", "emptyPassword"},
}

// sensitiveMarker stands for a sensitive value, as in a shown object.
const sensitiveMarker = "(sensitive value)"

// readable returns the status of an object as a default state shows it:
// without the engine's bookkeeping, with a sensitive value replaced by a
// marker, and without empty lists and false flags. The status is not
// changed.
func readable(k *kinds.Kind, kind string, status map[string]any) map[string]any {
	out := map[string]any{}
	for name, v := range status {
		if slices.Contains(internalFields[kind], name) {
			continue
		}
		if nv, keep := readableValue(k, []string{name}, v, slices.Contains(keepFalse[kind], name)); keep {
			out[name] = nv
		}
	}
	return out
}

// readableValue is readable for the value at path; keep says whether the
// value is left in. A false is kept when keepBool says so. An element of
// a list is never dropped, for that would move the others.
func readableValue(k *kinds.Kind, p []string, v any, keepBool bool) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for name, c := range x {
			if nv, keep := readableValue(k, append(slices.Clip(p), name), c, false); keep {
				out[name] = nv
			}
		}
		return out, len(out) > 0
	case []any:
		out := make([]any, len(x))
		for i, c := range x {
			out[i], _ = readableValue(k, append(slices.Clip(p), strconv.Itoa(i)), c, true)
		}
		return out, len(out) > 0
	case bool:
		return x, x || keepBool
	}
	if k != nil && k.IsSensitive(p) {
		return sensitiveMarker, true
	}
	return v, true
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package attribution

import (
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
)

// MaxEvidence bounds the evidence kept for one object: the latest
// records are kept.
const MaxEvidence = 10

// Window is the period between the previous pass and this one, by the
// host's clock. Records outside it are never used.
type Window struct {
	From, To time.Time
}

// Contains reports whether t falls in the window, ends included.
func (w Window) Contains(t time.Time) bool {
	return !t.Before(w.From) && !t.After(w.To)
}

// Object is one object a pass found added, changed or removed.
type Object struct {
	// Kind and ID name it; its key is Kind/ID.
	Kind, ID string
	// Statuses are its recorded statuses: the new one for an object added,
	// the old one for an object removed, both for one changed.
	Statuses []map[string]any
}

// Input is what Attribute works from.
type Input struct {
	// PassID is the pass that found the changes.
	PassID string
	Window Window
	// Objects are the changes, in the order to report them.
	Objects []Object
	Events  Events
	// Users maps user IDs to names, from the target's User objects.
	Users map[int64]string
	// Seal returns the keyed hash of a sensitive value.
	Seal func(string) string
	// Keep, when set, receives each sudo command line with the keyed hash
	// Seal gave it, for the caller to keep its text where only it may
	// read it; it decides which are kept.
	Keep func(sealed, text string)
}

// Attribute returns one attribution per object, in the order given.
func Attribute(in Input) []v1alpha1.Attribution {
	ev := inWindow(in.Events, in.Window)
	out := make([]v1alpha1.Attribution, 0, len(in.Objects))
	for _, o := range in.Objects {
		a := v1alpha1.Attribution{ID: o.Kind + "/" + o.ID, DetectedBy: in.PassID, Confidence: v1alpha1.ConfidenceUnknown}
		var found []v1alpha1.Evidence
		for _, p := range ev.Packages {
			if packageMatches(o, p) {
				found = append(found, packageEvidence(p, in.Seal))
				a.Confidence = v1alpha1.ConfidencePackage
			}
		}
		tokens := objectTokens(o)
		users := map[string]time.Time{}
		var firewall []CommandEvent
		if o.Kind == "FirewallRule" {
			firewall = firewallCommands(o, ev.Commands)
		}
		for _, c := range ev.Commands {
			if commandNames(c, tokens) || slices.Contains(firewall, c) {
				sealed := in.Seal(c.Command)
				if in.Keep != nil {
					in.Keep(sealed, c.Command)
				}
				found = append(found, v1alpha1.Evidence{
					Source: "sudo", At: c.At, User: c.User, RunAs: c.RunAs,
					Program: program(c.Command), Command: sealed,
				})
				users[c.User] = laterOf(users[c.User], c.At)
			}
		}
		for _, e := range ev.Audit {
			if auditNames(e, tokens) {
				x := v1alpha1.Evidence{Source: "auditd", At: e.At, Program: e.Exe, Rule: e.Rule}
				if x.Program == "" {
					x.Program = e.Comm
				}
				if e.AUID != nil {
					n := *e.AUID
					x.UID = &n
					x.User = in.Users[n]
					if x.User != "" {
						users[x.User] = laterOf(users[x.User], e.At)
					}
				}
				found = append(found, x)
			}
		}
		if a.Confidence == v1alpha1.ConfidenceUnknown && len(found) > 0 {
			a.Confidence = v1alpha1.ConfidenceEvidence
		}
		// How each user who acted came in: their last login before they
		// acted, in the window.
		for user, last := range users {
			var login *LoginEvent
			for i := range ev.Logins {
				l := &ev.Logins[i]
				if l.User == user && !l.At.After(last) && (login == nil || l.At.After(login.At)) {
					login = l
				}
			}
			if login != nil {
				found = append(found, v1alpha1.Evidence{
					Source: "sshd", At: login.At, User: login.User, From: login.From, Method: login.Method, Key: login.Key,
				})
			}
		}
		sort.SliceStable(found, func(i, j int) bool { return found[i].At.Before(found[j].At) })
		if len(found) > MaxEvidence {
			found = found[len(found)-MaxEvidence:]
		}
		a.Evidence = found
		out = append(out, a)
	}
	return out
}

// inWindow keeps the records that fall in the window.
func inWindow(e Events, w Window) Events {
	var out Events
	for _, p := range e.Packages {
		if w.Contains(p.At) {
			out.Packages = append(out.Packages, p)
		}
	}
	for _, c := range e.Commands {
		if w.Contains(c.At) {
			out.Commands = append(out.Commands, c)
		}
	}
	for _, l := range e.Logins {
		if w.Contains(l.At) {
			out.Logins = append(out.Logins, l)
		}
	}
	for _, a := range e.Audit {
		if w.Contains(a.At) {
			out.Audit = append(out.Audit, a)
		}
	}
	return out
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// packageEvidence is the evidence of a package operation. The command
// line that ran it is sealed.
func packageEvidence(p PackageEvent, seal func(string) string) v1alpha1.Evidence {
	x := v1alpha1.Evidence{
		Source: p.Source, At: p.At, User: p.User, Action: p.Action, Package: p.Name, Version: p.Version, Program: p.Program,
	}
	if p.UID != nil {
		n := *p.UID
		x.UID = &n
	}
	if p.Cmdline != "" {
		x.Command = seal(p.Cmdline)
	}
	return x
}

// packageMatches reports whether a package operation is about the object:
// the Package itself (by name, and by architecture when both sides give
// one), or a File owned by that package.
func packageMatches(o Object, p PackageEvent) bool {
	switch o.Kind {
	case "Package":
		for _, st := range o.Statuses {
			arch, _ := st["arch"].(string)
			name := strings.TrimSuffix(strings.TrimSuffix(o.ID, ":"+arch), "."+arch)
			if p.Name == name && (p.Arch == "" || arch == "" || p.Arch == arch || isAnyArch(arch) || isAnyArch(p.Arch)) {
				return true
			}
		}
	case "File":
		for _, st := range o.Statuses {
			owners, _ := st["packageOwner"].(string)
			for owner := range strings.SplitSeq(owners, ", ") {
				owner, _, _ = strings.Cut(owner, ":")
				if owner != "" && owner == p.Name {
					return true
				}
			}
		}
	}
	return false
}

func isAnyArch(a string) bool { return a == "all" || a == "noarch" }

// objectTokens are the words a command naming the object would hold: its
// identity, its path, the paths its status gives (a unit's file, a cron
// entry's file), and the forms commands use for a few kinds (a unit
// without .service, a package without its architecture).
func objectTokens(o Object) map[string]bool {
	t := map[string]bool{o.ID: true}
	switch o.Kind {
	case "Service":
		t[strings.TrimSuffix(o.ID, ".service")] = true
	case "Package":
		for _, st := range o.Statuses {
			arch, _ := st["arch"].(string)
			t[strings.TrimSuffix(strings.TrimSuffix(o.ID, ":"+arch), "."+arch)] = true
		}
	}
	for _, st := range o.Statuses {
		collectPaths(st, t)
	}
	return t
}

// collectPaths adds every absolute path among the string values of v.
func collectPaths(v any, t map[string]bool) {
	switch x := v.(type) {
	case string:
		if strings.HasPrefix(x, "/") && !strings.ContainsAny(x, " \t\n") {
			t[path.Clean(x)] = true
		}
	case map[string]any:
		for _, y := range x {
			collectPaths(y, t)
		}
	case []any:
		for _, y := range x {
			collectPaths(y, t)
		}
	}
}

// separators split a command line into words: blanks, quotes and the
// shell's operators, and = so that key=value names the key.
const separators = " \t'\"<>|;&()=,`"

// commandNames reports whether a command's words name one of the tokens,
// a relative path taken from the directory it ran in.
func commandNames(c CommandEvent, tokens map[string]bool) bool {
	for _, w := range strings.FieldsFunc(c.Command, func(r rune) bool { return strings.ContainsRune(separators, r) }) {
		if tokens[w] {
			return true
		}
		if strings.HasPrefix(w, "/") {
			if tokens[path.Clean(w)] {
				return true
			}
			continue
		}
		if c.PWD != "" && !strings.HasPrefix(w, "-") && tokens[joinPath(c.PWD, w)] {
			return true
		}
	}
	return false
}

// auditNames reports whether a system call touched one of the tokens.
func auditNames(e AuditEvent, tokens map[string]bool) bool {
	return slices.ContainsFunc(e.Paths, func(p string) bool { return tokens[path.Clean(p)] })
}

// joinPath resolves a relative path against a directory.
func joinPath(dir, p string) string {
	return path.Clean(path.Join(dir, p))
}

// program is the first word of a command line.
func program(cmd string) string {
	p, _, _ := strings.Cut(strings.TrimSpace(cmd), " ")
	return p
}

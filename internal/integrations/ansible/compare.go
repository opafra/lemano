// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
)

// HostCheck is the comparison of one host with the tasks of a check-mode
// run.
type HostCheck struct {
	Host   string `json:"host"`
	Target string `json:"target,omitempty"`
	// Generation is the generation the host's objects come from.
	Generation int64 `json:"generation"`
	// Counts holds how many objects are in each state, and NotTracked
	// how many tasks are not tracked.
	Counts CheckCounts `json:"counts"`
	// Coverage is the share of the host's meaningful objects that a task
	// manages, in percent; nil when the host has none.
	Coverage *int `json:"coverage"`
	// Meaningful and Managed are the two counts coverage is made of.
	Meaningful int `json:"meaningful"`
	Managed    int `json:"managed"`
	// Objects lists every object in sync, drifted, missing or forgotten.
	Objects []CheckedObject `json:"objects"`
	// Folders lists the folders in which every file is forgotten for
	// being owned by no package. Each stands for its files, which the
	// report leaves out of Objects unless every file is asked for.
	Folders []ForgottenFolder `json:"forgottenFolders,omitempty"`
	// NotListed counts the objects on the host that are not meaningful,
	// by the reason they are left out.
	NotListed []ReasonCount `json:"notListed,omitempty"`
	// NotTracked lists the tasks the check cannot compare.
	NotTracked []TaskRef `json:"notTracked,omitempty"`
}

// CheckCounts counts the objects of a host by state.
type CheckCounts struct {
	InSync     int `json:"inSync"`
	Drifted    int `json:"drifted"`
	Missing    int `json:"missing"`
	Forgotten  int `json:"forgotten"`
	NotTracked int `json:"notTracked"`
}

// CheckedObject is one object and its state.
type CheckedObject struct {
	// ID is "Kind/identity".
	ID    string `json:"id"`
	State string `json:"state"`
	// Part is set when the tasks manage only part of the object, such
	// as some lines of a file: the rest of it is neither drifted nor
	// forgotten.
	Part bool `json:"part,omitempty"`
	// Task is the task that manages the object; nil for a forgotten one.
	Task *TaskRef `json:"task,omitempty"`
	// Reason says why a forgotten object is listed.
	Reason string `json:"reason,omitempty"`
	// Folder is the forgotten folder that stands for this file, when
	// every file of the folder is owned by no package.
	Folder string `json:"folder,omitempty"`
	// Fields are the fields that changed since the baseline, and
	// Attribution who changed them, for a drifted or forgotten object
	// that changed since then.
	Fields      []v1alpha1.FieldChange `json:"fields,omitempty"`
	Attribution *v1alpha1.Attribution  `json:"attribution,omitempty"`
	// Diff is, for a drifted file, the content diff from what the task
	// would write to what the host holds, under the content rules of
	// lemano diff; NotShown says why it is not shown. ContentChanged
	// says whether the content differs from what the task would write,
	// compared in memory even when it is not shown; it is absent when
	// one side is not known, and NotShown then says the content was not
	// compared.
	Diff           string `json:"diff,omitempty"`
	NotShown       string `json:"notShown,omitempty"`
	ContentChanged *bool  `json:"contentChanged,omitempty"`
}

// TaskRef names a task: its name, module, role and place.
type TaskRef struct {
	Name   string `json:"name"`
	Action string `json:"action"`
	Role   string `json:"role,omitempty"`
	Path   string `json:"path,omitempty"`
	// Why says why a task is not tracked.
	Why string `json:"why,omitempty"`
}

// ReasonCount is a number of objects left out for one reason.
type ReasonCount struct {
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// RoleCoverage is the share of a role's tasks that map to objects.
type RoleCoverage struct {
	// Role is the role's name; empty for the plays' own tasks.
	Role       string    `json:"role"`
	Tasks      int       `json:"tasks"`
	Mapped     int       `json:"mapped"`
	Coverage   int       `json:"coverage"`
	NotTracked []TaskRef `json:"notTracked,omitempty"`
}

func taskRef(t TaskResult, why string) TaskRef {
	return TaskRef{Name: t.Name, Action: t.Action, Role: t.Role, Path: t.Path, Why: why}
}

// The ways a run can show only some of its tasks.
const (
	// SelectionTags: the run selected tasks with --tags or --skip-tags.
	SelectionTags = "tags"
	// SelectionStart: the run started at a task (--start-at-task).
	SelectionStart = "start"
)

// SelectionText says why a run that showed only some of its tasks gives
// no forgotten list.
func SelectionText(selection string) string {
	if selection == SelectionStart {
		return "this run started at a task"
	}
	return "this run selected tasks by tag"
}

// stateRank orders the states of an object several tasks manage: the
// worst one wins.
var stateRank = map[string]int{StateInSync: 0, StateDrifted: 1, StateMissing: 2}

// Compare compares the objects of a host's generation with the results
// of its tasks in a check-mode run. diff, when not nil, is the diff from
// the host's baseline to that generation: it gives the changed fields and
// their attribution.
//
// selection, when not empty, says why the run did not show every task
// (SelectionTags, SelectionStart): objects no task names are then only
// counted, with that reason, and coverage is not computed.
func Compare(host string, objs *v1alpha1.ObjectList, tasks []TaskResult, diff *v1alpha1.Diff, selection string) HostCheck {
	return CompareExplained(host, objs, tasks, diff, selection, Explain{})
}

// CompareExplained is Compare with what explains more objects, in the
// order of the chain: with the time of the host's first boot, a package
// first installed and a file created and last changed before it are part
// of the system image; a file a rule says a package's scripts make is
// that package's; an unowned file in a folder of one package's files is
// still listed, as added next to them. What is explained is counted, not
// listed.
func CompareExplained(host string, objs *v1alpha1.ObjectList, tasks []TaskResult, diff *v1alpha1.Diff, selection string, explain Explain) HostCheck {
	ex := newExplainer(explain, objs.Items)
	hc := HostCheck{Host: host, Target: objs.Target, Generation: objs.Generation, Objects: []CheckedObject{}}
	byID := map[string]*v1alpha1.ObjectItem{}
	for i := range objs.Items {
		it := &objs.Items[i]
		byID[it.Kind+"/"+it.ID] = it
	}
	got := map[string]*CheckedObject{}
	var order []string
	seenNT := map[string]bool{}
	for _, t := range tasks {
		claims, why := Claims(t)
		if why != "" {
			key := t.Path + "\x00" + t.Name + "\x00" + why
			if !seenNT[key] {
				seenNT[key] = true
				hc.NotTracked = append(hc.NotTracked, taskRef(t, why))
			}
			continue
		}
		for _, c := range claims {
			ids := matchClaim(c, objs.Items, byID)
			if len(ids) == 0 && c.ID == "" {
				// A Cron file or a firewall comment with no object: the
				// task's entry is missing when it would change.
				if t.Changed && !c.Absent && !c.Optional {
					ids = []string{c.Kind + "/" + strings.TrimPrefix(c.File+c.Comment, "/")}
					if c.File != "" {
						ids = []string{c.Kind + "/" + c.File}
					}
					if c.Fields != nil {
						ids = []string{c.Kind + "/" + fieldsID(c.Fields)}
					}
				} else {
					continue
				}
			}
			for _, id := range ids {
				state := StateInSync
				switch {
				case !t.Changed:
				case restartOnly(&t):
					// A restart or reload reports a change on every run:
					// it says nothing of the service's state.
				case c.Absent || byID[id] != nil:
					state = StateDrifted
				default:
					state = StateMissing
				}
				ref := taskRef(t, "")
				o, ok := got[id]
				if !ok {
					o = &CheckedObject{ID: id, State: state, Part: c.Part, Task: &ref}
					got[id] = o
					order = append(order, id)
					continue
				}
				o.Part = o.Part && c.Part
				if stateRank[state] > stateRank[o.State] {
					o.State, o.Task = state, &ref
				}
			}
		}
	}
	changed := map[string]*v1alpha1.Attribution{}
	if diff != nil {
		for i := range diff.Attribution {
			changed[diff.Attribution[i].ID] = &diff.Attribution[i]
		}
	}
	detail := func(o *CheckedObject) {
		if diff == nil {
			return
		}
		o.Fields = diff.Objects.Fields[o.ID]
		o.Attribution = changed[o.ID]
	}
	for _, id := range order {
		o := got[id]
		if o.State == StateDrifted {
			detail(o)
		}
		hc.Objects = append(hc.Objects, *o)
	}
	// What no task manages: forgotten when meaningful, else counted.
	notListed := map[[2]string]int{}
	meaningfulManaged := 0
	for i := range objs.Items {
		it := &objs.Items[i]
		id := it.Kind + "/" + it.ID
		meaningful, reason := meaningfulAt(it, byID, ex)
		if o, ok := got[id]; ok {
			if meaningful || o.Part {
				hc.Meaningful++
				meaningfulManaged++
			}
			continue
		}
		if !meaningful {
			notListed[[2]string{it.Kind, reason}]++
			continue
		}
		if selection != "" {
			notListed[[2]string{it.Kind, SelectionText(selection)}]++
			continue
		}
		hc.Meaningful++
		o := CheckedObject{ID: id, State: StateForgotten, Reason: reason}
		detail(&o)
		hc.Objects = append(hc.Objects, o)
	}
	if selection == "" {
		groupFolders(&hc, objs.Items)
	}
	hc.Managed = meaningfulManaged
	if hc.Meaningful > 0 && selection == "" {
		pc := hc.Managed * 100 / hc.Meaningful
		hc.Coverage = &pc
	}
	for k, n := range notListed {
		hc.NotListed = append(hc.NotListed, ReasonCount{Kind: k[0], Reason: k[1], Count: n})
	}
	sort.Slice(hc.NotListed, func(i, j int) bool {
		a, b := hc.NotListed[i], hc.NotListed[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Reason < b.Reason
	})
	for _, o := range hc.Objects {
		switch o.State {
		case StateInSync:
			hc.Counts.InSync++
		case StateDrifted:
			hc.Counts.Drifted++
		case StateMissing:
			hc.Counts.Missing++
		case StateForgotten:
			hc.Counts.Forgotten++
		}
	}
	hc.Counts.NotTracked = len(hc.NotTracked)
	return hc
}

// matchClaim returns the identities of the objects a claim names that
// the generation holds; for a claim by identity, that identity even when
// the generation does not hold it.
func matchClaim(c Claim, items []v1alpha1.ObjectItem, byID map[string]*v1alpha1.ObjectItem) []string {
	if c.ID != "" {
		id := c.Kind + "/" + c.ID
		if c.Kind == "Service" && byID[id] == nil && byID[id+".service"] != nil {
			id += ".service"
		}
		if c.Kind == "Package" && byID[id] == nil {
			id = c.Kind + "/" + unpinned(c.ID, byID)
		}
		return []string{id}
	}
	var out []string
	for i := range items {
		it := &items[i]
		if it.Kind != c.Kind {
			continue
		}
		if c.Fields != nil {
			if fieldsMatch(it, c.Fields) {
				out = append(out, it.Kind+"/"+it.ID)
			}
			continue
		}
		fileKey := "file"
		if it.Kind == "Sysctl" {
			fileKey = "source"
		}
		if c.File != "" && statusString(it, fileKey) == c.File || c.Comment != "" && statusString(it, "comment") == c.Comment {
			out = append(out, it.Kind+"/"+it.ID)
		}
	}
	return out
}

// unpinned returns the package a name pinned to a version names
// ("nginx-1.24.0-1.el9", as dnf takes it), when the generation holds a
// package of that name without the version; else name itself.
func unpinned(name string, byID map[string]*v1alpha1.ObjectItem) string {
	for i := len(name) - 1; i > 0; i-- {
		if name[i] == '-' && i+1 < len(name) && name[i+1] >= '0' && name[i+1] <= '9' && byID["Package/"+name[:i]] != nil {
			return name[:i]
		}
	}
	return name
}

// fieldsMatch reports whether an object's status has the values of
// fields, an absent field counting as empty.
func fieldsMatch(it *v1alpha1.ObjectItem, fields map[string]string) bool {
	for k, v := range fields {
		got := statusString(it, k)
		if k == "profile" {
			got = ufwProfile(it)
		}
		if got != v {
			return false
		}
	}
	return true
}

// ufwProfile returns the application profile a ufw rule's tuple names:
// the tuple holds the destination and source profiles before the
// direction when the rule names one.
func ufwProfile(it *v1alpha1.ObjectItem) string {
	w := strings.Fields(statusString(it, "expression"))
	if len(w) == 9 && w[6] != "-" {
		return w[6]
	}
	return ""
}

// fieldsID names a firewall rule a task wants and the host lacks.
func fieldsID(f map[string]string) string {
	if f["backend"] == "firewalld" {
		return "firewalld/" + f["zone"] + "/" + f["expression"]
	}
	return f["direction"] + "/" + f["protocol"] + "/" + f["port"] + "/" + f["source"]
}

func statusString(it *v1alpha1.ObjectItem, key string) string {
	s, _ := it.Status[key].(string)
	return s
}

func statusBool(it *v1alpha1.ObjectItem, key string) (value, ok bool) {
	value, ok = it.Status[key].(bool)
	return value, ok
}

// restartOnly reports whether a service task only restarts or reloads
// the service: state restarted or reloaded, nothing else it manages.
func restartOnly(t *TaskResult) bool {
	short, _ := shortName(t.Action)
	if objectModules[short] != "Service" {
		return false
	}
	if s := t.Args["state"]; s != "restarted" && s != "reloaded" {
		return false
	}
	return t.Args["enabled"] == "" && t.Args["masked"] == ""
}

func statusNumber(it *v1alpha1.ObjectItem, key string) (float64, bool) {
	switch v := it.Status[key].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	}
	return 0, false
}

// systemFiles are files of /etc that the system writes for itself, or
// that other kinds hold: they are never forgotten.
var systemFiles = []string{
	"/etc/passwd", "/etc/shadow", "/etc/group", "/etc/gshadow", "/etc/subuid", "/etc/subgid",
	"/etc/passwd-", "/etc/shadow-", "/etc/group-", "/etc/gshadow-", "/etc/subuid-", "/etc/subgid-",
	"/etc/hostname", "/etc/hosts", "/etc/resolv.conf", "/etc/machine-id", "/etc/adjtime", "/etc/mtab",
	"/etc/localtime", "/etc/timezone", "/etc/ld.so.cache", "/etc/fstab", "/etc/.pwd.lock", "/etc/shells",
	"/etc/sudoers", "/etc/crontab", "/etc/hostid", "/etc/.updated", "/etc/locale.conf", "/etc/default/locale",
	// ufw writes these from its rules and its state, which the FirewallRule
	// kind holds: written back as files they undo the rules, and ufw.conf's
	// ENABLED=yes before ufw has started makes its next command fail.
	ufwConf, "/etc/ufw/user.rules", "/etc/ufw/user6.rules",
}

// ufwConf holds whether ufw is on.
const ufwConf = "/etc/ufw/ufw.conf"

// systemDirs are folders of /etc whose files the system writes for
// itself (links that select alternatives, enabled units, generated
// certificates and host keys) or that other kinds hold.
var systemDirs = []string{
	"/etc/alternatives/", "/etc/systemd/system/", "/etc/systemd/user/", "/etc/ssl/certs/", "/etc/rc0.d/", "/etc/rc1.d/",
	"/etc/rc2.d/", "/etc/rc3.d/", "/etc/rc4.d/", "/etc/rc5.d/", "/etc/rc6.d/", "/etc/rcS.d/",
	"/etc/sudoers.d/", "/etc/cron.d/", "/etc/cron.daily/", "/etc/cron.hourly/", "/etc/cron.weekly/",
	"/etc/cron.monthly/", "/etc/sysctl.d/", "/etc/pki/", "/etc/udev/hwdb.bin", "/etc/selinux/",
	"/etc/dnf/protected.d/", "/etc/ssh/ssh_host_",
}

// isLocalProgram reports whether a file is in the places an administrator
// installs programs by hand.
func isLocalProgram(p string) bool {
	return strings.HasPrefix(p, "/usr/local/bin/") || strings.HasPrefix(p, "/usr/local/sbin/")
}

// Reasons a file is counted and not listed.
const (
	reasonNetworkConfig      = "the network configuration of this machine (rewritten at boot, never exported)"
	reasonMissingPackageFile = "a file its package ships that is missing on the host (nothing to export)"
)

// localUnits is where units written or overridden on the host live.
const localUnits = "/etc/systemd/system/"

var noLoginShells = []string{"", "/usr/sbin/nologin", "/sbin/nologin", "/bin/false", "/usr/bin/false", "/bin/sync", "/sbin/shutdown", "/sbin/halt"}

// Meaningful reports whether an object no task manages is listed as
// forgotten, and why; or, when it is not, the reason it is only counted.
// byID holds the generation's objects, by "Kind/identity".
func Meaningful(it *v1alpha1.ObjectItem, byID map[string]*v1alpha1.ObjectItem) (bool, string) {
	return meaningfulAt(it, byID, newExplainer(Explain{}, nil))
}

// Reasons of the system-image rule.
const (
	reasonImagePackage = "part of the system image (first installed before the first boot)"
	reasonImageFile    = "part of the system image (created and last changed before the first boot)"
	reasonImageMount   = "part of the system image (in an /etc/fstab last changed before the first boot)"
	// unexplained follows the reason of an object that the first boot
	// could not explain for lack of evidence: it stays listed.
	unexplainedPackage = "; could not be explained: no first-install time an upgrade keeps"
	unexplainedFile    = "; could not be explained: the file system keeps no birth time"
	unexplainedNotRead = "; could not be explained: the first boot and file times are read only when the host is read first (run without --no-refresh)"
)

// meaningfulAt is Meaningful with what explains more objects, the first
// rule that explains one winning:
//
//   - the system image, with the time of the host's first boot (0 when
//     not known turns it off). Only evidence an upgrade or a copy does
//     not move counts: a package's first install (dpkg's logs, its
//     documentation folder, dnf's history), a file's birth time. Without
//     it the object says it could not be explained, if no later rule
//     explains it;
//   - a package's scripts, for a file a rule names and whose package is
//     installed;
//   - a file added next to the files of one package is still listed,
//     with that package named.
func meaningfulAt(it *v1alpha1.ObjectItem, byID map[string]*v1alpha1.ObjectItem, ex *explainer) (bool, string) {
	m, why := meaningfulKind(it, byID)
	if !m {
		return m, why
	}
	if it.Kind == "File" && ex.DistroSources[it.ID] {
		return false, reasonDistroSource
	}
	// The first boot and the files' times come from the comparison's own
	// fresh pass: they are volatile. Without one, the image rule is off
	// and says so when the comparison asked for it.
	firstBoot := ex.FirstBoot
	notRead := ex.Image && !ex.TimesRead
	switch {
	case it.Kind == "Package" && why == reasonManual:
		if notRead {
			return true, why + unexplainedNotRead
		}
		if firstBoot <= 0 {
			break
		}
		t, ok := statusNumber(it, "firstInstalled")
		if !ok || t <= 0 {
			return true, why + unexplainedPackage
		}
		if int64(t) < firstBoot {
			return false, reasonImagePackage
		}
	case it.Kind == "File" && why == reasonUnowned:
		unexplained := ""
		switch {
		case notRead:
			unexplained = unexplainedNotRead
		case firstBoot <= 0:
		case ex.ImageFiles[it.ID]:
			return false, reasonImageFile
		case !ex.BirthTimes:
			unexplained = unexplainedFile
		}
		if pkg := ex.scriptOf(it.ID); pkg != "" {
			return false, reasonScriptOf + pkg
		}
		if c := ex.mountOf(it.ID); c != "" {
			return false, reasonMountOf + c
		}
		if pkg := ex.addedTo(it.ID); pkg != "" {
			why += reasonAddedTo + pkg
		}
		return true, why + unexplained
	case it.Kind == "Mount" && !notRead && firstBoot > 0 && ex.ImageFiles["/etc/fstab"]:
		// The fstab line came with the system image: fstab was not changed
		// since.
		return false, reasonImageMount
	case it.Kind == "Swap" && !notRead && firstBoot > 0 && ex.ImageFiles["/etc/fstab"] && statusString(it, "origin") == "fstab":
		return false, reasonImageMount
	}
	return m, why
}

// Reasons of the package-script rule and of a file added next to a
// package's files.
const (
	reasonDistroSource = "a source of the distribution itself (its key belongs to a package)"
	reasonScriptOf     = "made by the scripts of the package "
	reasonMountOf      = "used by the container "
	reasonAddedTo      = ", added next to the files of the package "
)

// reasonManual is the reason a package installed by hand is listed.
const reasonManual = "installed by hand (not as a dependency)"

func meaningfulKind(it *v1alpha1.ObjectItem, byID map[string]*v1alpha1.ObjectItem) (bool, string) {
	switch it.Kind {
	case "Package":
		if s, _ := statusBool(it, "installedWithSystem"); s {
			return false, "installed with the system"
		}
		if sec := statusString(it, "section"); sec != "" {
			if _, s, _ := strings.Cut(sec, "/"); s == "libs" || s == "oldlibs" || sec == "libs" || sec == "oldlibs" {
				return false, "a library"
			}
		}
		if m, _ := statusBool(it, "manual"); m {
			return true, reasonManual
		}
		return false, "installed as a dependency"
	case "File":
		return meaningfulFile(it)
	case "Service":
		if strings.HasPrefix(statusString(it, "fragmentPath"), localUnits) {
			return true, "unit file written on the host"
		}
		if d, ok := it.Status["dropIns"].([]any); ok {
			for _, p := range d {
				if s, _ := p.(string); strings.HasPrefix(s, localUnits) {
					return true, "unit overridden on the host"
				}
			}
		}
		return false, "unit files from packages (enabling a unit does not count)"
	case "User":
		uid, _ := statusNumber(it, "uid")
		sys, _ := statusBool(it, "system")
		if uid == 0 {
			return false, "the system's accounts"
		}
		if !sys {
			return true, "a person's account (not a system account)"
		}
		if !slices.Contains(noLoginShells, statusString(it, "shell")) {
			return true, "a system account with a login shell"
		}
		return false, "the system's accounts"
	case "Group":
		if m, ok := it.Status["members"].([]any); ok && len(m) > 0 {
			return true, "a group with members"
		}
		return false, "a group with no members"
	case "SshAuthorizedKey":
		return true, "an authorized key"
	case "SudoRule":
		if it.ID == "/etc/sudoers" {
			if f := byID["File//etc/sudoers"]; f != nil {
				if m, _ := statusBool(f, "packageModified"); m {
					return true, "sudo rules changed from the package's"
				}
			}
			return false, "the distribution's sudo rules"
		}
		if f := byID["File/"+it.ID]; f != nil && statusString(f, "ownership") == "package" {
			if m, _ := statusBool(f, "packageModified"); !m {
				return false, "the distribution's sudo rules"
			}
		}
		if n, _ := statusNumber(it, "entries"); n == 0 {
			return false, "a sudoers file with no rule"
		}
		return true, "a sudo rule outside the distribution's"
	case "Cron":
		f := statusString(it, "file")
		if strings.HasPrefix(f, "/var/spool/") {
			return true, "a user's crontab entry"
		}
		if o := byID["File/"+f]; o != nil {
			if statusString(o, "ownership") == "none" {
				return true, "a cron file owned by no package"
			}
			if m, _ := statusBool(o, "packageModified"); m {
				return true, "a cron file changed from its package's"
			}
		}
		return false, "cron entries as their package ships them"
	case "FirewallRule":
		return meaningfulRule(it, byID)
	case "Sysctl":
		s := statusString(it, "source")
		if s == "/etc/sysctl.conf" || strings.HasPrefix(s, "/etc/sysctl.d/") {
			return true, "a kernel setting set in /etc"
		}
		return false, "kernel settings from packages, or not persisted"
	case "Checkout":
		if n, _ := statusNumber(it, "changedFiles"); n > 0 {
			return true, "a version-control checkout, " + plural(int(n), "tracked file") + " changed in place"
		}
		return true, "a version-control checkout"
	case "Mount":
		if slices.Contains(bootMounts, it.ID) {
			return false, "the file systems the machine boots from"
		}
		if in, _ := statusBool(it, "inFstab"); in {
			return true, "a mount in /etc/fstab"
		}
		return false, "mounts not in /etc/fstab"
	case "Swap":
		switch statusString(it, "origin") {
		case "generator":
			return false, "swaps a generator makes at boot from its configuration file"
		case "unit":
			return true, "a swap turned on by a systemd unit"
		case "kernel":
			return true, "a swap turned on by hand, gone after a reboot"
		}
		return true, "a swap in /etc/fstab"
	}
	return false, fmt.Sprintf("%s objects are not compared", it.Kind)
}

// meaningfulRule lists the rules a firewall's configuration holds: ufw's
// rules, and the rules of a firewalld zone changed on the host (its file
// in /etc/firewalld/zones). The kernel's live rules are what the
// configurations, other programs and container engines load; they are
// counted, and the configuration files themselves are compared as files.
func meaningfulRule(it *v1alpha1.ObjectItem, byID map[string]*v1alpha1.ObjectItem) (bool, string) {
	if statusString(it, "entry") != "rule" {
		return false, "default policies"
	}
	switch statusString(it, "backend") {
	case "ufw":
		return true, "a ufw rule"
	case "firewalld":
		if byID["File//etc/firewalld/zones/"+statusString(it, "zone")+".xml"] != nil {
			return true, "a rule of a firewalld zone changed on the host"
		}
		return false, "rules of firewalld's zones as shipped"
	}
	return false, "live kernel rules (their configuration files are compared as files)"
}

func meaningfulFile(it *v1alpha1.ObjectItem) (bool, string) {
	p := it.ID
	added, _ := statusBool(it, "added")
	switch t := statusString(it, "type"); {
	case t == "dir":
		return false, "folders"
	case it.Status["credentials"] == true:
		return false, "files that hold credentials, never read"
	case added:
		// The target names it: it counts wherever it is.
		return true, ""
	case !strings.HasPrefix(p, "/etc/") && !isLocalProgram(p) && !strings.HasPrefix(p, "/usr/share/keyrings/"):
		return false, "files outside /etc as their package ships them"
	}
	if slices.Contains(systemFiles, p) || strings.HasPrefix(p, "/etc/firewalld/") && strings.HasSuffix(p, ".old") {
		// firewalld writes a .old copy of a file each time it saves it.
		return false, "files the system writes, or other kinds hold"
	}
	for _, d := range systemDirs {
		// A key a package source needs is not one of the certificates the
		// system holds; the SSH server's socket is held by no other kind.
		if strings.HasPrefix(p, d) && !strings.HasPrefix(p, "/etc/pki/rpm-gpg/") && !files.SSHSocketFile(p) {
			return false, "files the system writes, or other kinds hold"
		}
	}
	// A tool rewrites the network configuration at each boot, and it names
	// the hardware of one machine: the export never writes it, so it is
	// counted under this reason, not forgotten.
	if isNetworkConfig(p) {
		return false, reasonNetworkConfig
	}
	// A file its package ships and the host no longer has cannot be
	// exported or codified: there is no content. A removal that happens
	// later still shows in diff and history.
	if statusString(it, "type") == "missing" {
		return false, reasonMissingPackageFile
	}
	if m, _ := statusBool(it, "packageModified"); m {
		return true, "changed from its package's copy"
	}
	switch statusString(it, "ownership") {
	case "none":
		return true, "owned by no package"
	case "unknown":
		return false, "files on a host whose package manager is not read"
	}
	return false, "files as their package ships them"
}

// RolesCoverage computes, across hosts, the share of each role's tasks
// that map to objects, with the list of those that do not. A task is
// counted once, by its place, whatever the hosts and loop items.
func RolesCoverage(hosts map[string][]TaskResult) []RoleCoverage {
	type taskKey struct{ path, name string }
	byRole := map[string]*RoleCoverage{}
	seen := map[taskKey]bool{}
	names := make([]string, 0, len(hosts))
	for h := range hosts {
		names = append(names, h)
	}
	sort.Strings(names)
	for _, h := range names {
		for _, t := range hosts[h] {
			claims, why := Claims(t)
			if claims == nil && why == "" {
				continue
			}
			k := taskKey{t.Path, t.Name}
			if seen[k] {
				continue
			}
			seen[k] = true
			r := byRole[t.Role]
			if r == nil {
				r = &RoleCoverage{Role: t.Role}
				byRole[t.Role] = r
			}
			r.Tasks++
			if why == "" {
				r.Mapped++
			} else {
				r.NotTracked = append(r.NotTracked, taskRef(t, why))
			}
		}
	}
	var out []RoleCoverage
	for _, r := range byRole {
		r.Coverage = r.Mapped * 100 / r.Tasks
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Role < out[j].Role })
	return out
}

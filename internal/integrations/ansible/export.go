// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
)

// ExportOptions say what an export writes.
type ExportOptions struct {
	// All exports every object, not only the meaningful ones.
	All bool
	// PinVersions writes each package's installed version.
	PinVersions bool
	// Vault encrypts a secret file's content as an Ansible Vault value;
	// nil leaves each secret as a variable the user must define.
	Vault func(plain []byte) (string, error)
	// Only, when not nil, exports these objects alone ("Kind/identity"),
	// with the files they need: codify writes forgotten objects into
	// roles that already manage the others.
	Only map[string]bool
}

// ExportHost is one host to export: its latest objects, the content of
// the files ExportPaths names, and how to reach it.
type ExportHost struct {
	// Host is the host's inventory name.
	Host    string
	Objects *v1alpha1.ObjectList
	// Contents holds the content of files, by path, as the store gives
	// it. With a Vault, it also holds the content of secret files.
	Contents map[string]v1alpha1.FileContent
	// Address, Port and User are the inventory's connection settings.
	Address string
	Port    int
	User    string
	// Containers is what the fresh pass read of the host's container
	// engine; ContainersRead says whether there was a fresh pass (without
	// one nothing is known, which the README says).
	Containers     *ContainerFacts
	ContainersRead bool
	// Explain is what explains the host's objects, as for a check: what
	// a fresh pass read, and the rules of package scripts.
	Explain Explain
	// Facts are the host's latest facts, when known: its system and
	// release, and the ports of its SSH server.
	Facts *v1alpha1.Facts
}

// Project is an exported Ansible project: its files by relative path,
// what it holds, and for each host the tasks it runs, as the check sees
// them.
type Project struct {
	Files   map[string][]byte
	Summary ExportSummary
	Tasks   map[string][]TaskResult
	// Exported lists, for each host, the objects the project manages.
	Exported map[string][]string
}

// ExportSummary says what an export holds and what it left out.
type ExportSummary struct {
	Hosts []string `json:"hosts"`
	Roles []string `json:"roles"`
	// SharedFiles and SharedPackages are written once in the roles;
	// HostFiles (host_files/) and HostValues (host_vars/) per host.
	SharedFiles    int `json:"sharedFiles"`
	SharedPackages int `json:"sharedPackages"`
	HostFiles      int `json:"hostFiles"`
	HostValues     int `json:"hostValues"`
	// NotExported lists what was left out, and why.
	NotExported []NotExported `json:"notExported,omitempty"`
	// Secrets lists the variables that hold a secret file's content.
	Secrets []SecretVar `json:"secrets,omitempty"`
	// Containers counts the containers whose folders Lemano read; they and
	// their data are not moved.
	Containers int `json:"containers,omitempty"`
	// Vaulted is set when the secrets are written as Vault values.
	Vaulted bool `json:"vaulted,omitempty"`
	// OrderedByName lists the service roles with no usable systemd order.
	OrderedByName []string `json:"orderedByName,omitempty"`
}

// The reasons an object is not exported.
const (
	NotExportedLocalPackage = "installed from a local file: no repository can install it"
	NotExportedFirewall     = "a live kernel rule: its configuration file (/etc/nftables.conf) is exported as a file when changed"
	NotExportedFirewallUfw  = "a ufw rule bound to a network interface or to a source application profile"
	NotExportedFirewalld    = "a firewalld entry other than a service, a port or a rich rule"
	NotExportedUfwOff       = "ufw is on on the host, but some of its rules or policies were not exported (listed here): " +
		"the project leaves ufw off; add them, then enable ufw by hand"
	NotExportedUfwSSH = "ufw is on on the host, but no exported rule lets in the SSH server's port: " +
		"the project leaves ufw off; add the rule, then enable ufw by hand"
	NotExportedMountSecret = "the mount's options hold a password" //nolint:gosec // G101: a reason, not a credential
	NotExportedMountDisk   = "a local disk's mount: it names a disk of this machine, which another machine does not have"
	NotExportedSwapDisk    = "a swap partition or device: it names a disk of this machine, which another machine does not have"
	NotExportedSwapByHand  = "a swap turned on by hand: nothing turns it on again at boot"
	NotExportedSwapUnit    = "a swap turned on by a systemd unit or generator: the unit or its configuration is exported as a file when changed; make the swap area by hand"
	NotExportedSwapSize    = "a swap file whose size Lemano does not know: make it by hand"
	NotExportedNoFile      = "the file that holds it is not in Lemano's records"
	NotExportedCheckout    = "a checkout with no git remote or commit to clone from"
	NotExportedLink        = "a symbolic link: the project does not make links, make it by hand"
	// NotExportedCredentials: a file the target adds that holds
	// credentials, which Lemano never reads.
	NotExportedCredentials = "it holds credentials, which Lemano never reads or keeps: move or replace it by hand" //nolint:gosec // G101: a reason, not a credential
	NotExportedNetwork     = "the network configuration of this machine: it names its hardware and addresses, which another machine does not have; write the new machine's own"
)

// NotExported is an object left out of an export.
type NotExported struct {
	Host string `json:"host"`
	ID   string `json:"id"`
	// Why says why; for a file whose content Lemano does not keep, the
	// reason the content is not kept.
	Why string `json:"why"`
	// Copy is set for a file to copy by hand.
	Copy bool `json:"copy,omitempty"`
}

// SecretVar is a variable that holds the content of a file that may hold
// secrets.
type SecretVar struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Role is the role whose task writes the file.
	Role  string   `json:"role,omitempty"`
	Hosts []string `json:"hosts"`
}

// Role names of an export.
const (
	rolePackages = "packages"
	roleUsers    = "users"
	roleSystem   = "system"
	roleFiles    = "files"
	// roleCheckouts holds the version-control checkouts, one git task
	// each.
	roleCheckouts = "checkouts"
)

// hostSpecific are the files that describe one machine: they always stay
// per host, whatever the other hosts hold.
var hostSpecific = []string{
	"/etc/hostname", "/etc/hosts", "/etc/fstab",
}

// networkConfig is the configuration of a machine's network. It names
// hardware (a MAC address, an interface name) and addresses of this
// machine, so written on another one it can cut that machine off the
// network: it is never exported.
var networkConfig = []string{
	"/etc/netplan/", "/etc/network/interfaces", "/etc/NetworkManager/system-connections/",
	"/etc/sysconfig/network", "/etc/systemd/network/",
}

// isNetworkConfig reports whether a file is part of a machine's network
// configuration.
func isNetworkConfig(p string) bool {
	for _, n := range networkConfig {
		if strings.HasPrefix(p, n) {
			return true
		}
	}
	return false
}

func isHostSpecific(p string) bool {
	for _, h := range hostSpecific {
		if p == h || strings.HasSuffix(h, "/") && strings.HasPrefix(p, h) {
			return true
		}
	}
	return false
}

// fileItem is a file a role writes.
type fileItem struct {
	Path, Owner, Group, Mode string
	// Data is the content to write; nil for a secret.
	Data []byte
	// Secret is set when the content may hold secrets: it comes from a
	// variable.
	Secret bool
	// Vaulted is the Vault value of a secret's content.
	Vaulted string
	// Validate is a command that checks the file before it is put in
	// place; Notify the handler to run when it changes.
	Validate, Notify string
	// HostOnly is set for a file that describes the machine.
	HostOnly bool
	// Template is set when Data is a Jinja template: it names the new
	// machine's release or architecture from Ansible's facts.
	Template bool
}

func (f fileItem) same(g fileItem) bool {
	return f.Path == g.Path && f.Owner == g.Owner && f.Group == g.Group && f.Mode == g.Mode &&
		string(f.Data) == string(g.Data) && f.Secret == g.Secret && f.Template == g.Template
}

// dirItem is a folder a role makes before writing files in it.
type dirItem struct{ Path, Owner, Group, Mode string }

// serviceItem is the unit a service role manages.
type serviceItem struct {
	Unit    string
	Enabled *bool
	State   string
	Reload  bool
	// Masked is set for a unit the host masked: it has no state to set.
	Masked bool
}

// roleHost is what one role holds for one host.
type roleHost struct {
	// lists are the role's list variables, by name.
	lists   map[string][]any
	files   []fileItem
	dirs    []dirItem
	service *serviceItem
}

func newRoleHost() *roleHost { return &roleHost{lists: map[string][]any{}} }

func (r *roleHost) addFile(f fileItem) {
	for _, g := range r.files {
		if g.Path == f.Path {
			return
		}
	}
	r.files = append(r.files, f)
}

func (r *roleHost) addDir(d dirItem) {
	for _, e := range r.dirs {
		if e.Path == d.Path {
			return
		}
	}
	r.dirs = append(r.dirs, d)
}

// hostExport is what one host exports, by role.
type hostExport struct {
	host     ExportHost
	roles    map[string]*roleHost
	exported []string
	byID     map[string]*v1alpha1.ObjectItem
	// forgotten are the objects a check with no task lists.
	forgotten map[string]bool
	// execPaths are the unowned programs the written units start.
	execPaths []string
	// order is the start order between the host's services.
	order unitOrder
}

func (h *hostExport) role(name string) *roleHost {
	r := h.roles[name]
	if r == nil {
		r = newRoleHost()
		h.roles[name] = r
	}
	return r
}

// ExportPaths returns the files of a host whose content an export needs.
func ExportPaths(objs *v1alpha1.ObjectList, ex Explain, opts ExportOptions) []string {
	h := planHost(ExportHost{Objects: objs, Explain: ex}, opts, &ExportSummary{})
	var out []string
	for _, r := range h.roles {
		for _, f := range r.files {
			out = append(out, f.Path)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// ExportExecPaths returns the programs that the written units of a host
// start and that an export also needs. It reads the units from contents,
// so it follows a first read of the paths ExportPaths names.
func ExportExecPaths(objs *v1alpha1.ObjectList, ex Explain, opts ExportOptions, contents map[string]v1alpha1.FileContent) []string {
	opts.Vault = nil
	h := planHost(ExportHost{Objects: objs, Explain: ex, Contents: contents}, opts, &ExportSummary{})
	sort.Strings(h.execPaths)
	return slices.Compact(h.execPaths)
}

// selected reports whether an object is part of the export: with --only
// those named, with --all every one, otherwise what a check with no task
// would list as forgotten, through the same chain (the system image,
// package scripts, container mounts, folders).
func (h *hostExport) selected(it *v1alpha1.ObjectItem, opts ExportOptions) bool {
	if opts.Only != nil {
		return opts.Only[it.Kind+"/"+it.ID]
	}
	return opts.All || h.forgotten[it.Kind+"/"+it.ID]
}

// chooseForgotten compares the host with no task, as a check of an
// empty play would, and keeps what it lists as forgotten. The files of a
// folder entry are not exported one by one: the folder is listed to copy
// or deploy by hand.
func (h *hostExport) chooseForgotten(notExported func(id, why string, copyByHand bool)) {
	hc := CompareExplained(h.host.Host, h.host.Objects, nil, nil, "", h.host.Explain)
	h.forgotten = map[string]bool{}
	for _, o := range hc.Objects {
		if o.State == StateForgotten && o.Folder == "" {
			h.forgotten[o.ID] = true
		}
	}
	// The check counts the network configuration under a reason, not as
	// forgotten; the export still says it is left out.
	var net []string
	for id, o := range h.byID {
		if o.Kind != "File" || !isNetworkConfig(o.ID) || statusString(o, "type") != "file" {
			continue
		}
		if m, _ := statusBool(o, "packageModified"); statusString(o, "ownership") == "none" || m {
			net = append(net, id)
		}
	}
	sort.Strings(net)
	for _, id := range net {
		notExported(id, NotExportedNetwork, false)
	}
	for _, f := range hc.Folders {
		notExported("File/"+f.Path, fmt.Sprintf("a folder of %s owned by no package: copy or deploy it by hand", plural(f.Files, "file")), true)
	}
}

// planHost sorts a host's objects into roles.
func planHost(eh ExportHost, opts ExportOptions, sum *ExportSummary) *hostExport {
	h := &hostExport{host: eh, roles: map[string]*roleHost{}, byID: map[string]*v1alpha1.ObjectItem{}}
	items := eh.Objects.Items
	h.order = readUnitOrder(items)
	for i := range items {
		h.byID[items[i].Kind+"/"+items[i].ID] = &items[i]
	}
	notExported := func(id, why string, copyByHand bool) {
		sum.NotExported = append(sum.NotExported, NotExported{Host: eh.Host, ID: id, Why: why, Copy: copyByHand})
	}
	if opts.Only == nil && !opts.All {
		h.chooseForgotten(notExported)
	}
	// runBy names the service whose program is being added, for the reason
	// the program is left out.
	runBy := ""
	// fileOf makes the file item of a File object, or says why it is not
	// exported. owner and mode, when not empty, replace the record's.
	fileOf := func(p string) (fileItem, bool) {
		it := h.byID["File/"+p]
		if it == nil || statusString(it, "type") != "file" {
			return fileItem{}, false
		}
		if isNetworkConfig(p) {
			notExported("File/"+p, NotExportedNetwork, false)
			return fileItem{}, false
		}
		f := fileItem{Path: p, Owner: statusString(it, "owner"), Group: statusString(it, "group"), Mode: statusString(it, "mode"),
			HostOnly: isHostSpecific(p)}
		c, ok := eh.Contents[p]
		// Secret by the rules of a diff, including a name or content
		// that looks like it holds secrets (SecretRule is set even when
		// every content was asked for).
		f.Secret = !worldReadableMode(f.Mode) || files.HoldsSecrets(p) || files.SecretName(p) != "" || c.SecretRule != ""
		switch {
		case eh.Contents == nil:
			// Planning which contents to read.
		case ok && c.Reason == "" && len(c.Data) == 0:
			// Data is omitted when empty: nothing to hide, and a variable
			// the user must define would stop the play for no reason.
			f.Secret = false
			f.Data = []byte{}
		case f.Secret && opts.Vault != nil && ok && c.Data != nil:
			v, err := opts.Vault(c.Data)
			if err != nil {
				notExported("File/"+p, "could not encrypt: "+err.Error(), true)
				return fileItem{}, false
			}
			f.Vaulted = v
		case f.Secret && opts.Vault == nil && (!ok || c.Data == nil) && (c.Reason == "" || v1alpha1.ContentHidden(c.Reason)):
			// A variable the user defines.
		case !f.Secret && ok && c.Data != nil:
			f.Data = c.Data
			if isPackageSource(p) {
				f.Data, f.Template = adaptSource(p, c.Data, eh.Facts)
			}
		default:
			reason := c.Reason
			if !ok {
				reason = v1alpha1.ContentNotShownNotStored
			}
			why := "content not kept: " + v1alpha1.ContentNotShownText(reason, c.SecretRule)
			if runBy != "" {
				why = "the service " + runBy + " runs it, and it is not exported (" + why + "): the service will not start without it"
			}
			notExported("File/"+p, why, true)
			return fileItem{}, false
		}
		h.exported = append(h.exported, "File/"+p)
		return f, true
	}
	dirOf := func(r *roleHost, p string) {
		// Only a folder Lemano read is made, as it was: one it did not
		// read is left to the system (the package that owns it). The
		// folders on the way to a file the target adds are made too, the
		// outer first, as their owner has them.
		var chain []dirItem
		for d := path.Dir(p); d != "/etc" && d != "/" && d != "."; d = path.Dir(d) {
			it := h.byID["File/"+d]
			if it == nil || statusString(it, "type") != "dir" {
				break
			}
			h.exported = append(h.exported, "File/"+d)
			chain = append(chain, dirItem{Path: d, Owner: statusString(it, "owner"), Group: statusString(it, "group"), Mode: statusString(it, "mode")})
			if added, _ := statusBool(it, "added"); !added {
				break
			}
		}
		for i := len(chain) - 1; i >= 0; i-- {
			r.addDir(chain[i])
		}
	}
	addFile := func(role, p, validate, notify string) bool {
		f, ok := fileOf(p)
		if !ok {
			return false
		}
		f.Validate, f.Notify = validate, notify
		r := h.role(role)
		dirOf(r, p)
		r.addFile(f)
		return true
	}

	// Services first: the files of a service's package go to its role.
	ownerRole := map[string]string{}
	for i := range items {
		it := &items[i]
		if it.Kind != "Service" || !h.selected(it, opts) {
			continue
		}
		// Another name of a unit written on the host: the unit is read under
		// its own name, and systemd refuses to load this one.
		if f := statusString(it, "fragmentPath"); strings.HasPrefix(f, localUnits) && !strings.Contains(it.ID, "@") &&
			strings.TrimSuffix(path.Base(f), ".service") != strings.TrimSuffix(it.ID, ".service") {
			continue
		}
		role := roleName(strings.TrimSuffix(it.ID, ".service"))
		if sshUnit(it.ID) {
			role = roleSSHServer
		}
		r := h.role(role)
		svc := &serviceItem{Unit: it.ID}
		switch statusString(it, "unitFileState") {
		case "enabled":
			t := true
			svc.Enabled = &t
		case "disabled":
			f := false
			svc.Enabled = &f
		}
		svc.Masked = statusString(it, "unitFileState") == "masked"
		// A unit that is enabled and not running (a boot-time oneshot that
		// has not run since the last boot) keeps no state: stopping it would
		// undo what the boot does, and it reads as drifted after a reboot.
		// Nor does a unit started on demand, whose state is not recorded.
		active := statusString(it, "activeState")
		switch {
		case active == "active":
			svc.State = "started"
		case active != "" && (svc.Enabled == nil || !*svc.Enabled):
			svc.State = "stopped"
		}
		notify := "Restart " + strings.TrimSuffix(it.ID, ".service")
		if role == roleSSHServer {
			notify = notifySSHServer
		}
		// units are the files written on the host that define the service.
		var units []string
		frag := statusString(it, "fragmentPath")
		if strings.HasPrefix(frag, localUnits) {
			if addFile(role, frag, "", notify) {
				svc.Reload = true
				units = append(units, frag)
			}
		} else if f := h.byID["File/"+frag]; f != nil {
			if pkg := statusString(f, "packageOwner"); pkg != "" {
				if p := h.byID["Package/"+pkg]; p != nil && !localOrigin(p) {
					r.lists["packages"] = appendUnique(r.lists["packages"], pkg)
					ownerRole[pkg] = role
				}
			}
		}
		if d, ok := it.Status["dropIns"].([]any); ok {
			for _, x := range d {
				if s, _ := x.(string); strings.HasPrefix(s, localUnits) && addFile(role, s, "", notify) {
					svc.Reload = true
					units = append(units, s)
				}
			}
		}
		runBy = strings.TrimSuffix(it.ID, ".service")
		for _, u := range units {
			addUnitExecs(h, u, role, notify, runBy, addFile, notExported)
		}
		runBy = ""
		r.service = svc
		h.exported = append(h.exported, it.Kind+"/"+it.ID)
	}

	// The firewalld zones whose rules are written as tasks.
	taskZones := map[string]bool{}
	for i := range items {
		it := &items[i]
		if it.Kind == "FirewallRule" && h.selected(it, opts) {
			if list, _, _ := firewallItem(it); list == "firewalld_rules" {
				z := statusString(it, "zone")
				if !taskZones[z] && h.byID["File/"+zoneFile(z)] != nil {
					h.exported = append(h.exported, "File/"+zoneFile(z))
				}
				taskZones[z] = true
			}
		}
	}
	pinned := func(it *v1alpha1.ObjectItem) string {
		v := statusString(it, "version")
		if !opts.PinVersions || v == "" {
			return it.ID
		}
		if h.byID["Package/rpm"] != nil && h.byID["Package/dpkg"] == nil {
			return it.ID + "-" + v
		}
		return it.ID + "=" + v
	}
	groupsWanted := map[string]bool{}
	ufwOn, ufwAll := false, true
	// ufw's rules keep the source's order: the first rule that matches
	// decides, and each rule the module adds goes after the last one.
	ufwPos := map[string]float64{}
	for i := range items {
		it := &items[i]
		id := it.Kind + "/" + it.ID
		switch it.Kind {
		case "Package":
			if !h.selected(it, opts) {
				continue
			}
			if localOrigin(it) {
				notExported(id, NotExportedLocalPackage, false)
				continue
			}
			if role, ok := ownerRole[it.ID]; ok {
				r := h.role(role)
				r.lists["packages"] = replaceItem(r.lists["packages"], it.ID, pinned(it))
			} else {
				r := h.role(rolePackages)
				r.lists["names"] = appendUnique(r.lists["names"], pinned(it))
			}
			h.exported = append(h.exported, id)
		case "File":
			if added, _ := statusBool(it, "added"); added && it.Status["credentials"] == true {
				notExported(id, NotExportedCredentials, true)
				continue
			}
			if h.selected(it, opts) && statusString(it, "type") == "link" {
				if ok, _ := meaningfulFile(it); ok {
					notExported(id, NotExportedLink, false)
				}
				continue
			}
			if !h.selected(it, opts) || statusString(it, "type") != "file" {
				continue
			}
			if ok, _ := meaningfulFile(it); !ok && !exportableFile(it) {
				continue
			}
			if z, ok := zoneOfFile(it.ID); ok && taskZones[z] {
				// The zone's rules are tasks: its file is what firewalld
				// writes from them.
				continue
			}
			role := roleFiles
			if r, ok := ownerRole[statusString(it, "packageOwner")]; ok {
				role = r
			}
			notify, validate := "", ""
			if role != roleFiles {
				notify = "Restart " + role
				if s := h.roles[role].service; s != nil {
					notify = "Restart " + strings.TrimSuffix(s.Unit, ".service")
				}
			}
			switch {
			case isPackageSource(it.ID):
				if c, ok := eh.Contents[it.ID]; ok && h.distroSource(it.ID, c.Data) {
					notExported(id, NotExportedDistroSource, false)
					continue
				}
				role, notify = rolePackageSources, notifyRefreshCache
			case files.SSHServerFile(it.ID):
				role, notify = roleSSHServer, notifySSHServer
				if files.SSHConfigFile(it.ID) {
					validate = "/usr/sbin/sshd -t -f %s"
				}
			case isFirewallFile(it.ID):
				// Comes last, with the rules: no module writes nftables' rule
				// by rule, so its file is the rule set.
				role, notify = roleFirewall, ""
				if reloadsUfw(it.ID) {
					notify = notifyReloadUfw
				}
			}
			addFile(role, it.ID, validate, notify)
		case "User":
			if !h.selected(it, opts) {
				continue
			}
			u := map[string]any{"name": it.ID}
			// A system account's ID is the distribution's to assign: the
			// same number can belong to another account on another machine.
			if sys, _ := statusBool(it, "system"); sys {
				u["system"] = true
			} else if n, ok := statusNumber(it, "uid"); ok {
				u["uid"] = int(n)
			}
			if gid, ok := statusNumber(it, "gid"); ok {
				if g := groupByGID(items, int(gid)); g != "" {
					u["group"] = g
					groupsWanted[g] = true
				}
			}
			if gs, ok := it.Status["groups"].([]any); ok && len(gs) > 0 {
				var names []any
				for _, g := range gs {
					if s, _ := g.(string); s != "" {
						names = append(names, s)
						groupsWanted[s] = true
					}
				}
				u["groups"] = names
			}
			u["home"] = statusString(it, "home")
			if s := statusString(it, "shell"); s != "" {
				u["shell"] = s
			}
			r := h.role(roleUsers)
			r.lists["accounts"] = append(r.lists["accounts"], u)
			h.exported = append(h.exported, id)
		case "Group":
			if h.selected(it, opts) {
				groupsWanted[it.ID] = true
			}
		case "SshAuthorizedKey":
			if !h.selected(it, opts) {
				continue
			}
			f := statusString(it, "file")
			if f == "" || h.byID["File/"+f] == nil {
				notExported(id, NotExportedNoFile, false)
				continue
			}
			if addFile(roleUsers, f, "", "") {
				h.exported = append(h.exported, id)
				// The folder of the keys, when Lemano has no record of it,
				// as sshd wants it: the user's own, closed to others.
				if d := path.Dir(f); h.byID["File/"+d] == nil {
					fi := h.byID["File/"+f]
					h.role(roleUsers).addDir(dirItem{Path: d, Owner: statusString(fi, "owner"), Group: statusString(fi, "group"), Mode: "0700"})
				}
			}
		case "SudoRule":
			if !h.selected(it, opts) {
				continue
			}
			if addFile(roleUsers, it.ID, "/usr/sbin/visudo -cf %s", "") {
				h.exported = append(h.exported, id)
			}
		case "Cron":
			if !h.selected(it, opts) {
				continue
			}
			f := statusString(it, "file")
			if f == "" || h.byID["File/"+f] == nil {
				notExported(id, NotExportedNoFile, false)
				continue
			}
			if addFile(roleSystem, f, "", "") {
				h.exported = append(h.exported, id)
			}
		case "Sysctl":
			if !h.selected(it, opts) {
				continue
			}
			s := statusString(it, "source")
			if s == "" || h.byID["File/"+s] == nil {
				notExported(id, NotExportedNoFile, false)
				continue
			}
			if addFile(roleSystem, s, "", notifySysctl) {
				r := h.role(roleSystem)
				r.lists["sysctl_files"] = appendUnique(r.lists["sysctl_files"], s)
				h.exported = append(h.exported, id)
			}
		case "Checkout":
			if !h.selected(it, opts) {
				continue
			}
			// One git task: the checkout's files come from its remote,
			// never one by one.
			repo, commit := statusString(it, "remote"), statusString(it, "commit")
			if statusString(it, "vcs") != "git" || repo == "" || commit == "" {
				notExported(id, NotExportedCheckout, true)
				continue
			}
			c := map[string]any{"dest": it.ID, "repo": repo, "version": commit}
			r := h.role(roleCheckouts)
			r.lists["checkouts"] = append(r.lists["checkouts"], c)
			h.exported = append(h.exported, id)
		case "Mount":
			if !h.selected(it, opts) {
				continue
			}
			fs, _ := it.Status["fstab"].(map[string]any)
			if fs == nil {
				continue
			}
			if _, secret := fs["password"]; secret {
				notExported(id, NotExportedMountSecret, false)
				continue
			}
			if dev, _ := fs["device"].(string); localDiskSource(dev) {
				notExported(id, NotExportedMountDisk, false)
				continue
			}
			m := map[string]any{"path": it.ID, "src": fs["device"], "fstype": fs["fstype"]}
			if o, _ := fs["options"].(string); o != "" {
				m["opts"] = o
			}
			if d, ok := fs["dump"]; ok {
				m["dump"] = d
			}
			if p, ok := fs["pass"]; ok {
				m["passno"] = p
			}
			m["state"] = "present"
			if b, _ := statusBool(it, "mounted"); b {
				m["state"] = "mounted"
			}
			r := h.role(roleSystem)
			r.lists["mounts"] = append(r.lists["mounts"], m)
			h.exported = append(h.exported, id)
		case "Swap":
			if !h.selected(it, opts) {
				continue
			}
			if why := swapItem(it, h.role(roleSystem)); why != "" {
				notExported(id, why, false)
				continue
			}
			h.exported = append(h.exported, id)
		case "FirewallRule":
			isUfw := statusString(it, "backend") == "ufw"
			if b, _ := statusBool(it, "enabled"); b && isUfw {
				ufwOn = true
			}
			// ufw's default policies go with its rules: without them a
			// target keeps its own, which may block what the host allows.
			if !h.selected(it, opts) && (!isUfw || statusString(it, "entry") != "policy") {
				continue
			}
			list, rule, why := firewallItem(it)
			if rule == nil {
				notExported(id, why, false)
				if isUfw {
					ufwAll = false
				}
				continue
			}
			r := h.role(roleFirewall)
			if !containsItem(r.lists[list], rule) {
				r.lists[list] = append(r.lists[list], rule)
			}
			if list == "ufw_rules" {
				// The IPv4 and IPv6 copies of one rule are one item, at
				// the place of the first.
				k := canonicalJSON(rule)
				if p, ok := statusNumber(it, "position"); ok {
					if q, seen := ufwPos[k]; !seen || p < q {
						ufwPos[k] = p
					}
				}
			}
			h.exported = append(h.exported, id)
		}
	}
	if fw := h.roles[roleFirewall]; fw != nil && len(fw.lists["ufw_rules"]) > 1 {
		rules := fw.lists["ufw_rules"]
		sort.SliceStable(rules, func(i, j int) bool {
			return ufwPos[canonicalJSON(rules[i])] < ufwPos[canonicalJSON(rules[j])]
		})
	}
	// ufw is enabled only when every rule and policy of the host is in the
	// project: enabled with one missing, it could shut the user out.
	sshLetIn := true
	if ports, _ := sshPorts(eh.Facts); ufwOn && len(ports) > 0 {
		sshLetIn = false
		for _, p := range ports {
			sshLetIn = sshLetIn || ufwRuleLetsIn(h.role(roleFirewall).lists["ufw_rules"], p)
		}
	}
	switch {
	case ufwOn && ufwAll && sshLetIn:
		r := h.role(roleFirewall)
		r.lists["ufw_enabled"] = appendUnique(r.lists["ufw_enabled"], "yes")
	case ufwOn && !ufwAll:
		notExported("FirewallRule/ufw", NotExportedUfwOff, false)
	case ufwOn:
		notExported("FirewallRule/ufw", NotExportedUfwSSH, false)
	}
	// The modules that write the rules need the backend's own package on the
	// target, whether or not the system image of the source came with it.
	if fw := h.roles[roleFirewall]; fw != nil {
		for _, b := range []struct {
			pkg   string
			lists []string
		}{
			{"ufw", []string{"ufw_rules", "ufw_policies", "ufw_enabled"}},
			{"firewalld", []string{"firewalld_rules"}},
		} {
			if !slices.ContainsFunc(b.lists, func(l string) bool { return len(fw.lists[l]) > 0 }) || slices.Contains(h.exported, "Package/"+b.pkg) {
				continue
			}
			name := b.pkg
			p := h.byID["Package/"+b.pkg]
			if p != nil {
				if localOrigin(p) {
					continue
				}
				name = pinned(p)
				h.exported = append(h.exported, "Package/"+b.pkg)
			}
			r := h.role(rolePackages)
			r.lists["names"] = appendUnique(r.lists["names"], name)
		}
	}
	for i := range items {
		it := &items[i]
		if it.Kind != "Group" || !groupsWanted[it.ID] {
			continue
		}
		g := map[string]any{"name": it.ID}
		// A group in the system range keeps the ID the machine gives it, or
		// the one the package that makes it already gave it.
		if n, ok := statusNumber(it, "gid"); ok {
			if systemGroup(int(n)) {
				g["system"] = true
			} else {
				g["gid"] = int(n)
			}
		}
		r := h.role(roleUsers)
		r.lists["groups"] = append(r.lists["groups"], g)
		h.exported = append(h.exported, "Group/"+it.ID)
	}
	h.checkSourceKeys(notExported)
	sort.Strings(h.exported)
	h.exported = slices.Compact(h.exported)
	return h
}

// checkSourceKeys names the keys that a package source written by the
// export needs and that the project does not carry: without one the
// package cache cannot be refreshed. A key a package owns comes with it.
func (h *hostExport) checkSourceKeys(notExported func(id, why string, copyByHand bool)) {
	r := h.roles[rolePackageSources]
	if r == nil {
		return
	}
	for _, f := range r.files {
		for _, k := range sourceKeys(f.Data) {
			it := h.byID["File/"+k]
			if it != nil && statusString(it, "ownership") == "package" {
				continue
			}
			if slices.Contains(h.exported, "File/"+k) {
				continue
			}
			if it == nil && inKeyringFolder(k) {
				// The kind reads every key there that no package owns: no
				// record means a package's key, which comes with it.
				continue
			}
			why := "the key that the source " + f.Path + " names: without it the package cache cannot be refreshed; copy it by hand"
			if it == nil {
				why += " (Lemano does not read that place)"
			}
			notExported("File/"+k, why, true)
		}
	}
}

// addUnitExecs adds to a service's role the programs a written unit
// starts that no package owns, with their mode: a service whose program is
// missing does not start. What cannot be exported is listed with the
// service named.
func addUnitExecs(h *hostExport, unit, role, notify, service string, addFile func(role, p, validate, notify string) bool, notExported func(id, why string, copyByHand bool)) {
	if h.host.Contents == nil {
		return
	}
	c := h.host.Contents[unit]
	if c.Data == nil {
		notExported("Service/"+service, "what it runs was not looked at, since the content of "+unit+" is not read: check that the program exists on the new machine", false)
		return
	}
	for _, p := range unitExecs(c.Data) {
		it := h.byID["File/"+p]
		if it == nil {
			inPackageTree := false
			for _, d := range packageTrees {
				inPackageTree = inPackageTree || strings.HasPrefix(p, d)
			}
			if !inPackageTree {
				notExported("File/"+p, "the service "+service+" runs it, and Lemano does not read that place: copy it by hand", true)
			}
			continue
		}
		if statusString(it, "ownership") == "package" {
			continue
		}
		if statusString(it, "type") != "file" {
			notExported("File/"+p, "the service "+service+" runs it, and it is not a regular file: make it by hand", true)
			continue
		}
		h.execPaths = append(h.execPaths, p)
		addFile(role, p, "", notify)
	}
}

// zoneFile is the file firewalld keeps a zone's permanent rules in.
func zoneFile(zone string) string { return firewalldZones + zone + ".xml" }

const firewalldZones = "/etc/firewalld/zones/"

// zoneOfFile returns the zone a file of firewalld's zones folder holds,
// or its backup.
func zoneOfFile(p string) (string, bool) {
	name, ok := strings.CutPrefix(p, firewalldZones)
	if !ok {
		return "", false
	}
	name = strings.TrimSuffix(name, ".old")
	return strings.CutSuffix(name, ".xml")
}

// nftablesFiles are the rule sets nftables loads at boot.
var nftablesFiles = []string{"/etc/nftables.conf", "/etc/sysconfig/nftables.conf"}

// ufwRules maps the action Lemano records for a ufw rule to the rule
// argument of community.general.ufw.
var ufwRules = map[string]string{"accept": "allow", "drop": "deny", "reject": "reject", "limit": "limit"}

// firewallItem returns the list and the item of a firewall rule a role
// writes: a ufw rule by its tuple, a firewalld zone's service, port or
// rich rule. Other rules are not exported, and why says why.
func firewallItem(it *v1alpha1.ObjectItem) (list string, item map[string]any, why string) {
	switch statusString(it, "backend") {
	case "ufw":
		if statusString(it, "entry") == "policy" {
			pol, ok := ufwRules[statusString(it, "policy")]
			chain := statusString(it, "chain")
			if !ok || chain != "incoming" && chain != "outgoing" && chain != "routed" {
				return "", nil, NotExportedFirewallUfw
			}
			return "ufw_policies", map[string]any{"direction": chain, "default": pol}, ""
		}
		rule, ok := ufwRules[statusString(it, "action")]
		dir := statusString(it, "direction")
		words := strings.Fields(statusString(it, "expression"))
		// ufw's tuple: action, protocol, port, destination, source port,
		// source, then the destination and source application profiles
		// when the rule names one, then the direction.
		if !ok || len(words) != 7 && len(words) != 9 || words[len(words)-1] != "in" && words[len(words)-1] != "out" {
			return "", nil, NotExportedFirewallUfw
		}
		m := map[string]any{"rule": rule}
		switch {
		case strings.HasPrefix(words[0], "route:"):
			m["route"] = true
		case dir == "in" || dir == "out":
			m["direction"] = dir
		default:
			return "", nil, NotExportedFirewallUfw
		}
		if len(words) == 9 {
			if words[6] == "-" || words[7] != "-" {
				return "", nil, NotExportedFirewallUfw
			}
			m["name"] = words[6]
		} else {
			if p := statusString(it, "protocol"); p != "" && p != "any" {
				m["proto"] = p
			}
			if p := statusString(it, "port"); p != "" {
				m["port"] = strings.ReplaceAll(p, "-", ":")
			}
			// The source port, the tuple's fifth word.
			if sp := words[4]; sp != "any" && sp != "" {
				m["from_port"] = sp
			}
		}
		if s := statusString(it, "source"); s != "" {
			m["from_ip"] = s
		}
		if d := statusString(it, "destination"); d != "" {
			m["to_ip"] = d
		}
		if c := statusString(it, "comment"); c != "" {
			m["comment"] = c
		}
		return "ufw_rules", m, ""
	case "firewalld":
		key, val, _ := strings.Cut(statusString(it, "expression"), " ")
		arg := map[string]string{"service": "service", "port": "port", "rich-rule": "rich_rule"}[key]
		if arg == "" || val == "" {
			return "", nil, NotExportedFirewalld
		}
		return "firewalld_rules", map[string]any{"zone": statusString(it, "zone"), arg: val}, ""
	}
	return "", nil, NotExportedFirewall
}

// exportableFile reports whether --all exports a file the forgotten
// rules leave out: never the files the system writes for itself.
func exportableFile(it *v1alpha1.ObjectItem) bool {
	p := it.ID
	if added, _ := statusBool(it, "added"); added {
		return true
	}
	if !strings.HasPrefix(p, "/etc/") && !isLocalProgram(p) && !strings.HasPrefix(p, "/usr/share/keyrings/") || slices.Contains(systemFiles, p) {
		return false
	}
	for _, d := range systemDirs {
		if strings.HasPrefix(p, d) && !files.SSHSocketFile(p) {
			return false
		}
	}
	return statusString(it, "ownership") != "unknown"
}

// localOrigin reports whether a package came from a local file.
func localOrigin(it *v1alpha1.ObjectItem) bool {
	o := statusString(it, "origin")
	return o == "local" || o == "@commandline"
}

func groupByGID(items []v1alpha1.ObjectItem, gid int) string {
	for i := range items {
		if items[i].Kind == "Group" {
			if n, ok := statusNumber(&items[i], "gid"); ok && int(n) == gid {
				return items[i].ID
			}
		}
	}
	return ""
}

func worldReadableMode(mode string) bool {
	bits, err := strconv.ParseUint(mode, 8, 32)
	return err == nil && bits&0o004 != 0
}

func appendUnique(list []any, v string) []any {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

// replaceItem puts v in place of name (the unpinned name) in list.
func replaceItem(list []any, name, v string) []any {
	for i, x := range list {
		if x == name {
			list[i] = v
			return list
		}
	}
	return append(list, v)
}

// roleName makes a role name of a unit name: lower case letters, digits
// and underscores, starting with a letter; never one of the export's own
// roles.
func roleName(unit string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(unit) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	n := strings.Trim(b.String(), "_")
	if n == "" || n[0] < 'a' || n[0] > 'z' {
		n = "svc_" + n
	}
	if slices.Contains([]string{rolePackages, roleUsers, roleSystem, roleFiles, rolePackageSources, roleSSHServer, roleFirewall, roleCheckouts}, n) {
		n += "_service"
	}
	return n
}

// slug makes a variable name part of a path.
// maxHintPath is the longest path a variable's hint names: with a longer
// one the line would pass the length a linter allows (160 characters), so
// the hint names the file by the end of its path and the README gives it
// whole.
const maxHintPath = 30

// contentHint is the hint of a content variable left undefined: the file
// and what to do.
func contentHint(p, what string) string {
	if len(p) > maxHintPath {
		p = "..." + p[len(p)-maxHintPath+3:]
	}
	return "The content of " + p + ": " + what
}

func slug(p string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(p) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	s := strings.Trim(b.String(), "_")
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	// A long path keeps its end, and a hash of the whole keeps names
	// apart: the lines that hold the name stay short.
	const maxSlug = 40
	if len(s) > maxSlug {
		sum := sha256.Sum256([]byte(p))
		s = strings.TrimLeft(s[len(s)-maxSlug:], "_") + "_" + hex.EncodeToString(sum[:4])
	}
	return s
}

func canonicalJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Export writes the project of the hosts.
func Export(hosts []ExportHost, opts ExportOptions) (*Project, error) {
	if len(hosts) == 0 {
		return nil, fmt.Errorf("no host to export")
	}
	sum := ExportSummary{Vaulted: opts.Vault != nil}
	var plans []*hostExport
	for _, eh := range hosts {
		sum.Hosts = append(sum.Hosts, eh.Host)
		plans = append(plans, planHost(eh, opts, &sum))
	}
	return render(plans, sum)
}

// ContainerFacts is what a container engine's command line listed as
// running on a host: volatile, read by the fresh pass, never stored.
type ContainerFacts struct {
	Engine     string   `json:"engine"`
	Running    int      `json:"running"`
	Images     []string `json:"images,omitempty"`
	MoreImages int      `json:"moreImages,omitempty"`
	Groups     []string `json:"groups,omitempty"`
	Cluster    bool     `json:"cluster,omitempty"`
	Volumes    int      `json:"volumes"`
	Networks   int      `json:"networks"`
}

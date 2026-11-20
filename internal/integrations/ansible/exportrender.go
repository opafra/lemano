// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"fmt"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// omap is a YAML mapping that keeps its order.
type omap []kv

type kv struct {
	K string
	V any
}

// vaultValue is an Ansible Vault value, written with the !vault tag.
type vaultValue string

// node converts a value to a YAML node.
func node(v any) *yaml.Node {
	switch x := v.(type) {
	case omap:
		n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		for _, e := range x {
			n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: e.K}, node(e.V))
		}
		return n
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			ri, rj := keyRank(keys[i]), keyRank(keys[j])
			if ri != rj {
				return ri < rj
			}
			return keys[i] < keys[j]
		})
		m := omap{}
		for _, k := range keys {
			m = append(m, kv{k, x[k]})
		}
		return node(m)
	case []any:
		n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		if len(x) == 0 {
			n.Style = yaml.FlowStyle
		}
		for _, e := range x {
			n.Content = append(n.Content, node(e))
		}
		return n
	case []string:
		a := make([]any, len(x))
		for i, s := range x {
			a[i] = s
		}
		return node(a)
	case rawNode:
		return x.n
	case vaultValue:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!vault", Style: yaml.LiteralStyle, Value: string(x)}
	case string:
		n := &yaml.Node{}
		_ = n.Encode(x)
		if strings.Contains(x, ":") && strings.Trim(x, "0123456789:") == "" {
			// A YAML 1.1 reader, as Ansible's is, reads 22:30 as a
			// number in base 60: a port range stays a string.
			n.Style = yaml.DoubleQuotedStyle
		}
		return n
	default:
		n := &yaml.Node{}
		_ = n.Encode(x)
		return n
	}
}

// keyRank puts the naming keys of an item first.
func keyRank(k string) int {
	switch k {
	case "name", "path":
		return 0
	}
	return 1
}

// yamlDoc writes v as a YAML document.
func yamlDoc(comment string, v any) []byte {
	var b bytes.Buffer
	b.WriteString("---\n")
	if comment != "" {
		for _, l := range strings.Split(strings.TrimRight(comment, "\n"), "\n") {
			b.WriteString(strings.TrimRight("# "+l, " ") + "\n")
		}
	}
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(node(v))
	_ = enc.Close()
	return b.Bytes()
}

// configRanks places the configuration roles, which set no service's state.
var configRanks = map[string]int{rolePackageSources: 0, rolePackages: 1, roleUsers: 2, roleCheckouts: 3,
	roleFiles: 4, roleSystem: 6, roleSSHServer: 7, roleFirewall: 8}

// configRole reports whether a role is not a service's own role.
func configRole(name string) bool {
	_, ok := configRanks[name]
	return ok
}

// startFile is the tasks file that sets a service's state, run after every role.
const startFile = "start.yml"

// roleOrder sorts roles by what each needs from those before it: package
// sources before the packages; the packages before the accounts, since a
// package makes its own groups; checkouts before the files, which may be
// added inside them; the files before the services that read them; and
// last what can cut the play's connection, the SSH server and then the
// firewall. Service roles follow systemd's start order; it also returns
// those placed by name.
func roleOrder(names []string, plans []*hostExport) ([]string, []string) {
	var out, services []string
	for _, n := range names {
		if configRole(n) {
			out = append(out, n)
		} else {
			services = append(services, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return configRanks[out[i]] < configRanks[out[j]] })
	ordered, byName := serviceRoleOrder(services, plans)
	i := sort.Search(len(out), func(i int) bool { return configRanks[out[i]] > configRanks[roleFiles] })
	return slices.Concat(out[:i], ordered, out[i:]), byName
}

// exportVars collects each host's variables.
type exportVars map[string]omap

func (h exportVars) set(host, k string, v any) { h[host] = append(h[host], kv{k, v}) }

// listVars are the list variables of each role, in their order in the
// tasks.
var listVars = []string{"names", "packages", "groups", "accounts", "dirs", "mounts", "swaps", "checkouts", "sysctl_files", "ufw_rules", "ufw_policies", "ufw_enabled", "firewalld_rules"}

// hostOnlyLists are the lists whose items always stay per host.
var hostOnlyLists = map[string]bool{"mounts": true, "swaps": true, "checkouts": true}

func render(plans []*hostExport, sum ExportSummary) (*Project, error) {
	p := &Project{Files: map[string][]byte{}, Tasks: map[string][]TaskResult{}, Exported: map[string][]string{}}
	roleHosts := map[string][]*hostExport{}
	for _, h := range plans {
		for name, r := range h.roles {
			if len(r.lists) == 0 && len(r.files) == 0 && r.service == nil {
				continue
			}
			roleHosts[name] = append(roleHosts[name], h)
		}
		p.Exported[h.host.Host] = h.exported
	}
	var roles []string
	for name := range roleHosts {
		roles = append(roles, name)
	}
	roles, sum.OrderedByName = roleOrder(roles, plans)
	sum.Roles = roles
	for _, h := range plans {
		sum.Containers += containerCount(h)
	}
	hv := exportVars{}
	secrets := map[string]*SecretVar{}
	var startRoles []string
	needPosix, needGeneral := false, false

	for _, role := range roles {
		hs := roleHosts[role]
		defaults := omap{}
		var tasks, handlers []any
		// Folders become a list like the others.
		for _, h := range hs {
			r := h.roles[role]
			for _, d := range r.dirs {
				r.lists["dirs"] = append(r.lists["dirs"], map[string]any{"path": d.Path, "owner": d.Owner, "group": d.Group, "mode": d.Mode})
			}
		}
		// listRef is the expression of a list: its shared items and the
		// host's own.
		listRef := map[string]string{}
		for _, v := range listVars {
			name := role + "_" + v
			present := false
			for _, h := range hs {
				if len(h.roles[role].lists[v]) > 0 {
					present = true
				}
			}
			if !present {
				continue
			}
			shared := []any{}
			if !hostOnlyLists[v] {
				first := hs[0].roles[role].lists[v]
				for _, it := range first {
					in := true
					for _, h := range hs[1:] {
						if !containsItem(h.roles[role].lists[v], it) {
							in = false
							break
						}
					}
					if in {
						shared = append(shared, it)
					}
				}
			}
			extra := false
			for _, h := range hs {
				var own []any
				for _, it := range h.roles[role].lists[v] {
					if !containsItem(shared, it) {
						own = append(own, it)
					}
				}
				if len(own) > 0 {
					extra = true
					hv.set(h.host.Host, name+"_host", own)
					sum.HostValues++
				}
			}
			ref := name
			if len(shared) > 0 || !extra {
				defaults = append(defaults, kv{name, shared})
				if role == rolePackages || v == "packages" {
					sum.SharedPackages += len(shared)
				}
			} else {
				ref = ""
			}
			if extra {
				defaults = append(defaults, kv{name + "_host", []any{}})
				if ref == "" {
					ref = name + "_host"
				} else {
					ref += " + " + name + "_host"
				}
			}
			listRef[v] = "{{ " + ref + " }}"
		}

		// Files: shared when every host of the role has the same.
		type pathFiles struct {
			path  string
			files map[string]fileItem
		}
		var paths []string
		byPath := map[string]*pathFiles{}
		for _, h := range hs {
			for _, f := range h.roles[role].files {
				pf := byPath[f.Path]
				if pf == nil {
					pf = &pathFiles{path: f.Path, files: map[string]fileItem{}}
					byPath[f.Path] = pf
					paths = append(paths, f.Path)
				}
				pf.files[h.host.Host] = f
			}
		}
		sort.Strings(paths)
		var sharedFiles []fileItem
		hostFiles := map[string][]any{}
		hostSecrets := map[string][]any{}
		hostTemplates := map[string][]any{}
		for _, path := range paths {
			pf := byPath[path]
			first := pf.files[hs[0].host.Host]
			shared := !first.HostOnly && len(pf.files) == len(hs)
			for _, f := range pf.files {
				if !f.same(first) {
					shared = false
				}
			}
			varName := role + "_content_" + slug(path)
			if first.Secret {
				defaults = append(defaults, kv{varName, "{{ undef(hint='" + contentHint(path, "see README.md") + "') }}"})
				s := secrets[varName]
				if s == nil {
					s = &SecretVar{Name: varName, Path: path, Role: role}
					secrets[varName] = s
				}
				for _, h := range hs {
					if f, ok := pf.files[h.host.Host]; ok {
						s.Hosts = append(s.Hosts, h.host.Host)
						if f.Vaulted != "" {
							hv.set(h.host.Host, varName, vaultValue(f.Vaulted))
						}
					}
				}
			}
			if shared {
				sharedFiles = append(sharedFiles, first)
				if !first.Secret {
					if first.Template {
						p.Files["roles/"+role+"/templates"+path+".j2"] = first.Data
					} else {
						p.Files["roles/"+role+"/files"+path] = first.Data
					}
					sum.SharedFiles++
				}
				continue
			}
			for _, h := range hs {
				f, ok := pf.files[h.host.Host]
				if !ok {
					continue
				}
				item := map[string]any{"path": f.Path, "owner": f.Owner, "group": f.Group, "mode": f.Mode}
				if f.Validate != "" {
					item["validate"] = f.Validate
				}
				if f.Secret {
					item["var"] = varName
					hostSecrets[h.host.Host] = append(hostSecrets[h.host.Host], item)
					continue
				}
				if f.Template {
					p.Files["host_files/"+h.host.Host+f.Path+".j2"] = f.Data
					hostTemplates[h.host.Host] = append(hostTemplates[h.host.Host], item)
				} else {
					p.Files["host_files/"+h.host.Host+f.Path] = f.Data
					hostFiles[h.host.Host] = append(hostFiles[h.host.Host], item)
				}
				sum.HostFiles++
			}
		}
		for _, h := range hs {
			if l := hostFiles[h.host.Host]; len(l) > 0 {
				hv.set(h.host.Host, role+"_host_files", l)
			}
			if l := hostSecrets[h.host.Host]; len(l) > 0 {
				hv.set(h.host.Host, role+"_host_secret_files", l)
			}
			if l := hostTemplates[h.host.Host]; len(l) > 0 {
				hv.set(h.host.Host, role+"_host_templates", l)
			}
		}
		anyHostFiles, anyHostSecrets, anyHostTemplates := len(hostFiles) > 0, len(hostSecrets) > 0, len(hostTemplates) > 0
		if anyHostTemplates {
			defaults = append(defaults, kv{role + "_host_templates", []any{}})
		}
		if anyHostFiles {
			defaults = append(defaults, kv{role + "_host_files", []any{}})
		}
		if anyHostSecrets {
			defaults = append(defaults, kv{role + "_host_secret_files", []any{}})
		}

		// The handler a file of the role notifies.
		var svc *serviceItem
		for _, h := range hs {
			if s := h.roles[role].service; s != nil {
				svc = s
				break
			}
		}
		notify := ""
		if svc != nil {
			notify = "Restart " + strings.TrimSuffix(svc.Unit, ".service")
		}
		if role == roleSSHServer {
			notify = notifySSHServer
		}
		sysctlNotify := false
		// A service role sets its state at the end of the play.
		deferred := !configRole(role)
		var startTasks []any

		// Tasks.
		// The list in one task: the package manager runs once.
		if ref, ok := listRef["names"]; ok {
			tasks = append(tasks, omap{{"name", "Install the packages installed by hand"},
				{"ansible.builtin.package", omap{{"name", ref}, {"state", "present"}}}})
		}
		if ref, ok := listRef["packages"]; ok {
			tasks = append(tasks, omap{{"name", "Install the packages of " + role},
				{"ansible.builtin.package", omap{{"name", ref}, {"state", "present"}}}})
		}
		if ref, ok := listRef["groups"]; ok {
			tasks = append(tasks, omap{{"name", "Create the groups"},
				{"ansible.builtin.group", omap{{"name", "{{ item.name }}"}, {"gid", "{{ item.gid | default(omit) }}"},
					{"system", "{{ item.system | default(omit) }}"}}},
				{"loop", ref}, {"loop_control", omap{{"label", "{{ item.name }}"}}}})
		}
		if ref, ok := listRef["accounts"]; ok {
			tasks = append(tasks, omap{{"name", "Create the accounts"},
				{"ansible.builtin.user", omap{
					{"name", "{{ item.name }}"}, {"uid", "{{ item.uid | default(omit) }}"}, {"system", "{{ item.system | default(omit) }}"},
					{"group", "{{ item.group | default(omit) }}"}, {"groups", "{{ item.groups | default(omit) }}"},
					{"append", "{{ item.groups is defined }}"}, {"home", "{{ item.home | default(omit) }}"}, {"shell", "{{ item.shell | default(omit) }}"}}},
				{"loop", ref}, {"loop_control", omap{{"label", "{{ item.name }}"}}}})
		}
		if ref, ok := listRef["dirs"]; ok {
			tasks = append(tasks, omap{{"name", "Create the folders of the files"},
				{"ansible.builtin.file", omap{{"path", "{{ item.path }}"}, {"state", "directory"},
					{"owner", "{{ item.owner }}"}, {"group", "{{ item.group }}"}, {"mode", "{{ item.mode }}"}}},
				{"loop", ref}, {"loop_control", omap{{"label", "{{ item.path }}"}}}})
		}
		reloadUfw := false
		fileNotify := func(f fileItem) string {
			switch f.Notify {
			case notifySysctl:
				sysctlNotify = true
			case notifyReloadUfw:
				reloadUfw = true
			}
			return f.Notify
		}
		for _, f := range sharedFiles {
			args := omap{}
			if f.Secret {
				args = append(args, kv{"content", "{{ " + role + "_content_" + slug(f.Path) + " }}"})
			} else {
				src := strings.TrimPrefix(f.Path, "/")
				if f.Template {
					src += ".j2"
				}
				args = append(args, kv{"src", src})
			}
			args = append(args, kv{"dest", f.Path}, kv{"owner", f.Owner}, kv{"group", f.Group}, kv{"mode", f.Mode})
			if f.Validate != "" {
				args = append(args, kv{"validate", f.Validate})
			}
			module := "ansible.builtin.copy"
			if f.Template {
				module = "ansible.builtin.template"
			}
			t := omap{{"name", "Write " + f.Path}, {module, args}}
			if n := fileNotify(f); n != "" {
				t = append(t, kv{"notify", n})
			}
			tasks = append(tasks, t)
		}
		loopNotify := notify
		for _, h := range hs {
			for _, f := range h.roles[role].files {
				switch f.Notify {
				case notifySysctl:
					sysctlNotify = true
				case notifyReloadUfw:
					reloadUfw = true
				}
				if f.Notify != "" && loopNotify == "" {
					loopNotify = f.Notify
				}
			}
		}
		if anyHostFiles {
			t := omap{{"name", "Write the files that differ between hosts or describe this host"},
				{"ansible.builtin.copy", omap{{"src", "{{ playbook_dir }}/host_files/{{ inventory_hostname }}{{ item.path }}"},
					{"dest", "{{ item.path }}"}, {"owner", "{{ item.owner }}"}, {"group", "{{ item.group }}"}, {"mode", "{{ item.mode }}"},
					{"validate", "{{ item.validate | default(omit) }}"}}},
				{"loop", "{{ " + role + "_host_files }}"}, {"loop_control", omap{{"label", "{{ item.path }}"}}}}
			if loopNotify != "" {
				t = append(t, kv{"notify", loopNotify})
			}
			tasks = append(tasks, t)
		}
		if anyHostTemplates {
			t := omap{{"name", "Write the sources that name the release or the architecture and differ between hosts"},
				{"ansible.builtin.template", omap{{"src", "{{ playbook_dir }}/host_files/{{ inventory_hostname }}{{ item.path }}.j2"},
					{"dest", "{{ item.path }}"}, {"owner", "{{ item.owner }}"}, {"group", "{{ item.group }}"}, {"mode", "{{ item.mode }}"}}},
				{"loop", "{{ " + role + "_host_templates }}"}, {"loop_control", omap{{"label", "{{ item.path }}"}}}}
			if loopNotify != "" {
				t = append(t, kv{"notify", loopNotify})
			}
			tasks = append(tasks, t)
		}
		if anyHostSecrets {
			t := omap{{"name", "Write the files that may hold secrets and differ between hosts"},
				{"ansible.builtin.copy", omap{{"content", "{{ lookup('ansible.builtin.vars', item.var) }}"},
					{"dest", "{{ item.path }}"}, {"owner", "{{ item.owner }}"}, {"group", "{{ item.group }}"}, {"mode", "{{ item.mode }}"},
					{"validate", "{{ item.validate | default(omit) }}"}}},
				{"loop", "{{ " + role + "_host_secret_files }}"}, {"loop_control", omap{{"label", "{{ item.path }}"}}}}
			if loopNotify != "" {
				t = append(t, kv{"notify", loopNotify})
			}
			tasks = append(tasks, t)
		}
		if ref, ok := listRef["ufw_rules"]; ok {
			needGeneral = true
			tasks = append(tasks, omap{{"name", "Add the ufw rules"},
				{"community.general.ufw", omap{{"rule", "{{ item.rule }}"}, {"direction", "{{ item.direction | default(omit) }}"},
					{"route", "{{ item.route | default(omit) }}"}, {"name", "{{ item.name | default(omit) }}"},
					{"proto", "{{ item.proto | default(omit) }}"}, {"to_port", "{{ item.port | default(omit) }}"},
					{"from_port", "{{ item.from_port | default(omit) }}"},
					{"from_ip", "{{ item.from_ip | default(omit) }}"}, {"to_ip", "{{ item.to_ip | default(omit) }}"},
					{"comment", "{{ item.comment | default(omit) }}"}}},
				{"loop", ref}})
		}
		// The policies after the rules: on a target where ufw is on, a
		// deny policy set first would cut the connection before the rule
		// that lets it in.
		if ref, ok := listRef["ufw_policies"]; ok {
			needGeneral = true
			tasks = append(tasks, omap{{"name", "Set the ufw default policies"},
				{"community.general.ufw", omap{{"default", "{{ item.default }}"}, {"direction", "{{ item.direction }}"}}},
				{"loop", ref}})
		}
		if on, ok := listRef["ufw_enabled"]; ok {
			// Last, once every rule and policy of the host is in place.
			expr := strings.TrimSuffix(strings.TrimPrefix(on, "{{ "), " }}")
			tasks = append(tasks, omap{{"name", "Enable ufw"},
				{"community.general.ufw", omap{{"state", "enabled"}}}, {"when", "(" + expr + ") | length > 0"}})
		}
		if ref, ok := listRef["firewalld_rules"]; ok {
			needPosix = true
			tasks = append(tasks, omap{{"name", "Add the firewalld rules"},
				{"ansible.posix.firewalld", omap{{"zone", "{{ item.zone }}"}, {"service", "{{ item.service | default(omit) }}"},
					{"port", "{{ item.port | default(omit) }}"}, {"rich_rule", "{{ item.rich_rule | default(omit) }}"},
					{"state", "enabled"}, {"permanent", true}, {"immediate", true}}},
				{"loop", ref}})
		}
		if ref, ok := listRef["checkouts"]; ok {
			// At the commit each host is at; the module refuses to
			// overwrite local changes unless told to force.
			tasks = append(tasks, omap{{"name", "Clone the checkouts"},
				{"ansible.builtin.git", omap{{"repo", "{{ item.repo }}"}, {"dest", "{{ item.dest }}"}, {"version", "{{ item.version }}"}}},
				{"loop", ref}, {"loop_control", omap{{"label", "{{ item.dest }}"}}}})
		}
		if ref, ok := listRef["mounts"]; ok {
			needPosix = true
			tasks = append(tasks, omap{{"name", "Mount the file systems of /etc/fstab"},
				{"ansible.posix.mount", omap{{"path", "{{ item.path }}"}, {"src", "{{ item.src }}"}, {"fstype", "{{ item.fstype }}"},
					{"opts", "{{ item.opts | default(omit) }}"}, {"dump", "{{ item.dump | default(omit) }}"},
					{"passno", "{{ item.passno | default(omit) }}"}, {"state", "{{ item.state }}"}}},
				{"loop", ref}, {"loop_control", omap{{"label", "{{ item.path }}"}}}})
		}
		if ref, ok := listRef["swaps"]; ok {
			needPosix = true
			tasks = append(tasks, swapTasks(ref)...)
		}
		if svc != nil {
			unit := strings.TrimSuffix(svc.Unit, ".service")
			enabledSet, enabledAll, stateAll := 0, true, true
			var firstEnabled *bool
			reload := false
			for _, h := range hs {
				s := h.roles[role].service
				if s == nil {
					continue
				}
				reload = reload || s.Reload
				if s.Enabled != nil {
					enabledSet++
					if firstEnabled == nil {
						firstEnabled = s.Enabled
					} else if *firstEnabled != *s.Enabled {
						enabledAll = false
					}
				}
				if s.State != svc.State {
					stateAll = false
				}
			}
			args := omap{{"name", unit}}
			start := omap{{"name", unit}}
			if enabledSet > 0 {
				ref := "{{ " + role + "_enabled }}"
				if enabledSet < len(hs) {
					ref = "{{ " + role + "_enabled | default(omit) }}"
				}
				if enabledAll && enabledSet == len(hs) {
					defaults = append(defaults, kv{role + "_enabled", *firstEnabled})
				} else {
					for _, h := range hs {
						if s := h.roles[role].service; s != nil && s.Enabled != nil {
							hv.set(h.host.Host, role+"_enabled", *s.Enabled)
							sum.HostValues++
						}
					}
				}
				args = append(args, kv{"enabled", ref})
			}
			hasState := false
			for _, h := range hs {
				if s := h.roles[role].service; s != nil && s.State != "" {
					hasState = true
				}
			}
			if hasState {
				if stateAll {
					defaults = append(defaults, kv{role + "_state", svc.State})
				} else {
					for _, h := range hs {
						if s := h.roles[role].service; s != nil {
							hv.set(h.host.Host, role+"_state", s.State)
							sum.HostValues++
						}
					}
				}
				// An empty value means no state: the unit is only enabled.
				stateArg := kv{"state", "{{ " + role + "_state | default(omit, true) }}"}
				if deferred {
					start = append(start, stateArg)
				} else {
					args = append(args, stateArg)
				}
			}
			if reload {
				args = append(args, kv{"daemon_reload", true})
			}
			var setState omap
			if !deferred || len(args) > 1 || len(start) == 1 {
				name := "Set the state of " + unit
				if deferred {
					name = "Set whether " + unit + " starts at boot"
				}
				setState = omap{{"name", name}, {"ansible.builtin.systemd_service", args}}
			}
			startTask := omap{{"name", "Set the state of " + unit}, {"ansible.builtin.systemd_service", start}}
			// A masked unit cannot be started or enabled: on the hosts that
			// masked it, the one thing to do is mask it.
			anyMasked, allMasked := false, true
			for _, h := range hs {
				if s := h.roles[role].service; s != nil {
					anyMasked = anyMasked || s.Masked
					allMasked = allMasked && s.Masked
				}
			}
			mask := omap{{"name", "Mask " + unit}, {"ansible.builtin.systemd_service", omap{{"name", unit}, {"masked", true}}}}
			switch {
			case allMasked:
				tasks = append(tasks, mask)
			case anyMasked:
				defaults = append(defaults, kv{role + "_masked", false})
				for _, h := range hs {
					if s := h.roles[role].service; s != nil && s.Masked {
						hv.set(h.host.Host, role+"_masked", true)
						sum.HostValues++
					}
				}
				tasks = append(tasks, append(mask, kv{"when", role + "_masked"}))
				if setState != nil {
					tasks = append(tasks, append(setState, kv{"when", "not " + role + "_masked"}))
				}
				if len(start) > 1 {
					startTasks = append(startTasks, append(startTask, kv{"when", "not " + role + "_masked"}))
				}
			default:
				if setState != nil {
					tasks = append(tasks, setState)
				}
				if len(start) > 1 {
					startTasks = append(startTasks, startTask)
				}
			}
			switch {
			case role == roleSSHServer || notify == "":
			case hasState:
				// Restart only a service that runs: a handler must not start a
				// stopped one.
				live := role + "_live"
				handlers = append(handlers,
					omap{{"name", "Read whether " + unit + " runs"},
						{"ansible.builtin.systemd_service", omap{{"name", unit}}},
						{"register", live}, {"failed_when", false}, {"listen", notify}},
					omap{{"name", notify},
						{"ansible.builtin.systemd_service", omap{{"name", unit}, {"state", "restarted"}, {"daemon_reload", reload}}},
						{"when", []any{"(" + role + "_state | default('')) == 'started'",
							"(" + live + ".status.ActiveState | default('')) == 'active'"}}})
			default:
				// A unit that is only enabled is not restarted, but systemd
				// must read its new files.
				handlers = append(handlers, omap{{"name", notify},
					{"ansible.builtin.systemd_service", omap{{"daemon_reload", true}}}})
			}
		}
		if ref, ok := listRef["sysctl_files"]; ok && sysctlNotify {
			// Each file alone: the distribution's own files may set keys
			// the host does not let it change.
			handlers = append(handlers, omap{{"name", notifySysctl},
				{"ansible.builtin.command", omap{{"cmd", "sysctl -p {{ item }}"}}}, {"loop", ref}, {"changed_when", true}})
		}
		if reloadUfw {
			needGeneral = true
			handlers = append(handlers, omap{{"name", notifyReloadUfw}, {"community.general.ufw", omap{{"state", "reloaded"}}}})
		}
		switch role {
		case rolePackageSources:
			tasks = append(tasks, flushHandlers())
			handlers = append(handlers, refreshCacheHandlers()...)
		case roleSSHServer:
			t, h, d := sshServerTail(hs, hv, &sum)
			tasks = append(tasks, t...)
			handlers = append(handlers, h...)
			defaults = append(defaults, d...)
		}
		dir := "roles/" + role + "/"
		comment := roleComment(role)
		p.Files[dir+"tasks/main.yml"] = yamlDoc(comment, tasks)
		if len(startTasks) > 0 {
			p.Files[dir+"tasks/"+startFile] = yamlDoc("Starts or stops the service. The play runs this after every role,\nthe firewall's included.", startTasks)
			startRoles = append(startRoles, role)
		}
		if len(handlers) > 0 {
			p.Files[dir+"handlers/main.yml"] = yamlDoc("", handlers)
		}
		if len(defaults) > 0 {
			p.Files[dir+"defaults/main.yml"] = yamlDoc("Values every host of this role shares. A host's own values are in\nhost_vars/HOST.yml.", defaults)
		}
		// No meta/main.yml: the roles are the project's own, not for
		// publishing, and their licence is the user's to choose.
		// The tasks each host runs, as a check sees them.
		for _, h := range hs {
			p.Tasks[h.host.Host] = append(p.Tasks[h.host.Host], hostTasks(role, h, sharedFiles, append(append([]any{}, hostFiles[h.host.Host]...), hostTemplates[h.host.Host]...), hostSecrets[h.host.Host], h.roles[role].lists)...)
		}
	}

	// Roles some hosts lack run only where host_roles names them.
	var play []any
	partial := false
	for _, role := range roles {
		e := omap{{"role", role}, {"tags", "role_" + role}}
		if len(roleHosts[role]) < len(plans) {
			e = append(e, kv{"when", "'" + role + "' in host_roles"})
			partial = true
		}
		if role != rolePackageSources {
			// In check mode nothing is written: a task can fail only because
			// what an earlier task would have done is not there, as a package
			// from a source not yet written. A real run stops at any failure.
			e = append(e, kv{"ignore_errors", "{{ ansible_check_mode }}"})
		}
		play = append(play, e)
	}
	// Services start after every role has run, as at boot. A static import
	// keeps each task in its role, for its tag and for a check.
	var post []any
	for _, role := range startRoles {
		e := omap{{"name", "Set the state of the " + role + " service"},
			{"ansible.builtin.import_role", omap{{"name", role}, {"tasks_from", startFile}}}, {"tags", "role_" + role}}
		if len(roleHosts[role]) < len(plans) {
			e = append(e, kv{"when", "'" + role + "' in host_roles"})
		}
		e = append(e, kv{"ignore_errors", "{{ ansible_check_mode }}"})
		post = append(post, e)
	}
	if partial {
		for _, h := range plans {
			var mine []any
			for _, role := range roles {
				for _, x := range roleHosts[role] {
					if x == h {
						mine = append(mine, role)
					}
				}
			}
			hv[h.host.Host] = append(omap{{"host_roles", mine}}, hv[h.host.Host]...)
		}
	}
	pre := becomeCheckTasks()
	haveSource := false
	for _, h := range plans {
		if f := h.host.Facts; f != nil && f.OS != nil {
			src := omap{{"distribution", f.OS.PrettyName}, {"version", f.OS.VersionID}, {"codename", f.OS.VersionCodename}, {"architecture", f.Arch}}
			hv.set(h.host.Host, "export_source", src)
			haveSource = true
		}
	}
	if haveSource {
		// Shown, never a stop: the user sees what the project was read from.
		// Short lines: the generated files pass the linter's line length.
		cond := "export_source is defined and (\n" +
			"  (export_source.version | string) != (ansible_facts.distribution_version | default(''))\n" +
			"  or export_source.architecture != (ansible_facts.architecture | default('')))"
		pre = append(pre, omap{{"name", "Show where the project comes from when this machine differs"},
			{"ansible.builtin.debug", omap{{"msg", []any{
				"Exported from {{ export_source.distribution }} ({{ export_source.architecture }}), applied to",
				"{{ ansible_facts.distribution | default('?') }} {{ ansible_facts.distribution_version | default('?') }}",
				"({{ ansible_facts.architecture | default('?') }}). Package sources follow this machine; see README.md."}}}},
			{"when", rawNode{&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.LiteralStyle, Value: cond}}},
			{"failed_when", false}, {"tags", "always"}})
	}
	// Facts are gathered by a task after the check of sudo, so that the
	// gathering itself runs without pipelining where sudo needs a terminal.
	site := omap{{"name", "Apply the exported configuration"}, {"hosts", "all"}, {"become", true}, {"gather_facts", false},
		{"pre_tasks", pre}, {"roles", play}}
	if len(post) > 0 {
		site = append(site, kv{"post_tasks", post})
	}
	p.Files["ansible.cfg"] = []byte(ansibleCfg)
	p.Files["site.yml"] = yamlDoc("Applies the configuration exported from the hosts of inventory.yml.", []any{site})
	inv := omap{}
	for _, h := range plans {
		vars := omap{}
		if h.host.Address != "" && h.host.Address != h.host.Host {
			vars = append(vars, kv{"ansible_host", h.host.Address})
		}
		if h.host.Port != 0 && h.host.Port != 22 {
			vars = append(vars, kv{"ansible_port", h.host.Port})
		}
		if h.host.User != "" {
			vars = append(vars, kv{"ansible_user", h.host.User})
		}
		if len(vars) == 0 {
			inv = append(inv, kv{h.host.Host, nil})
		} else {
			inv = append(inv, kv{h.host.Host, vars})
		}
	}
	p.Files["inventory.yml"] = yamlDoc("", omap{{"all", omap{{"hosts", inv}}}})
	p.Files["group_vars/all.yml"] = yamlDoc("Values for every host. The roles' own defaults are in\nroles/ROLE/defaults/main.yml.", omap{})
	for _, h := range plans {
		vars := hv[h.host.Host]
		p.Files["host_vars/"+h.host.Host+".yml"] = yamlDoc("Values of "+h.host.Host+" that differ from the other hosts, or describe it.", vars)
	}
	var colls []any
	if needPosix {
		colls = append(colls, omap{{"name", "ansible.posix"}})
	}
	if needGeneral {
		colls = append(colls, omap{{"name", "community.general"}})
	}
	if len(colls) > 0 {
		p.Files["requirements.yml"] = yamlDoc("Install with: ansible-galaxy collection install -r requirements.yml",
			omap{{"collections", colls}})
	}
	names := make([]string, 0, len(secrets))
	for n := range secrets {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		sum.Secrets = append(sum.Secrets, *secrets[n])
	}
	sort.SliceStable(sum.NotExported, func(i, j int) bool {
		a, b := sum.NotExported[i], sum.NotExported[j]
		if a.Host != b.Host {
			return a.Host < b.Host
		}
		return a.ID < b.ID
	})
	p.Summary = sum
	p.Files["README.md"] = readme(plans, roleHosts, sum, needPosix || needGeneral)
	return p, nil
}

// flushHandlers is the task that runs the handlers notified so far.
func flushHandlers() omap {
	return omap{{"name", "Apply what the files above changed"}, {"ansible.builtin.meta", "flush_handlers"}}
}

// refreshCacheHandlers refresh the package manager's cache once its
// sources changed. In check mode the sources are not written, so there is
// nothing new to read.
func refreshCacheHandlers() []any {
	return []any{
		omap{{"name", notifyRefreshCache}, {"ansible.builtin.apt", omap{{"update_cache", true}}},
			{"when", []any{"not ansible_check_mode", "ansible_facts['os_family'] == 'Debian'"}}},
		omap{{"name", "Refresh the package cache with dnf"}, {"ansible.builtin.dnf", omap{{"update_cache", true}}},
			{"when", []any{"not ansible_check_mode", "ansible_facts['os_family'] == 'RedHat'"}}, {"listen", notifyRefreshCache}},
	}
}

// sshServerTail returns what makes the SSH server's new configuration take
// effect, with the handlers and defaults it needs. The whole configuration
// is tested first. Under socket activation systemd holds the port, from a
// generator that reads sshd's configuration: the generator runs on a
// daemon-reload, and the socket must restart with its service stopped, or
// it may refuse to listen. Connections already open survive, since
// stopping the service leaves their processes alone.
func sshServerTail(hs []*hostExport, hv exportVars, sum *ExportSummary) (tasks, handlers []any, defaults omap) {
	const (
		unit   = "ssh_server_unit"
		socket = "ssh_server_socket"
		active = socket + ".status.ActiveState | default('') == 'active'"
	)
	defaults = omap{{unit, "{{ 'ssh' if ansible_facts['os_family'] == 'Debian' else 'sshd' }}"}}
	listen := func(name string, rest ...kv) omap {
		return append(omap{{"name", name}}, append(rest, kv{"listen", notifySSHServer})...)
	}
	handlers = []any{
		listen("Test the SSH server's whole configuration",
			kv{"ansible.builtin.command", omap{{"cmd", "/usr/sbin/sshd -t"}}}, kv{"changed_when", false}),
		listen("Run the unit generators again",
			kv{"ansible.builtin.systemd_service", omap{{"daemon_reload", true}}}),
		listen("Read whether systemd holds the SSH server's port",
			kv{"ansible.builtin.systemd_service", omap{{"name", "{{ " + unit + " }}.socket"}}},
			kv{"register", socket}, kv{"failed_when", false}, kv{"changed_when", false}),
		listen("Stop the SSH server so that its socket can restart",
			kv{"ansible.builtin.systemd_service", omap{{"name", "{{ " + unit + " }}.service"}, {"state", "stopped"}}},
			kv{"when", active}),
		listen("Restart the SSH server's socket",
			kv{"ansible.builtin.systemd_service", omap{{"name", "{{ " + unit + " }}.socket"}, {"state", "restarted"}}},
			kv{"when", active}),
		listen("Restart the SSH server",
			kv{"ansible.builtin.systemd_service", omap{{"name", "{{ " + unit + " }}.service"}, {"state", "restarted"}}},
			kv{"when", "not (" + active + ")"}),
	}
	tasks = []any{flushHandlers()}
	// The server must listen where the firewall will let it in, before the
	// firewall is on. Asked from the host itself: the play keeps the
	// connection it has, and a new one to another port would need that
	// port's host key.
	var first []any
	same := true
	for i, h := range hs {
		ports, everywhere := sshPorts(h.host.Facts)
		if len(ports) == 0 || !everywhere {
			return tasks, handlers, defaults
		}
		list := make([]any, len(ports))
		for j, p := range ports {
			list[j] = p
		}
		if i == 0 {
			first = list
		} else if canonicalJSON(first) != canonicalJSON(list) {
			same = false
		}
	}
	if same {
		defaults = append(defaults, kv{"ssh_server_ports", first})
	} else {
		for _, h := range hs {
			ports, _ := sshPorts(h.host.Facts)
			list := make([]any, len(ports))
			for j, p := range ports {
				list[j] = p
			}
			hv.set(h.host.Host, "ssh_server_ports", list)
			sum.HostValues++
		}
	}
	tasks = append(tasks, omap{{"name", "Wait for the SSH server on its ports"},
		{"ansible.builtin.wait_for", omap{{"port", "{{ item }}"}, {"timeout", 30}}},
		{"loop", "{{ ssh_server_ports }}"}, {"when", "not ansible_check_mode"}})
	return tasks, handlers, defaults
}

func containsItem(list []any, it any) bool {
	c := canonicalJSON(it)
	for _, x := range list {
		if canonicalJSON(x) == c {
			return true
		}
	}
	return false
}

func roleDescription(role string) string {
	switch role {
	case rolePackages:
		return "Packages installed by hand"
	case roleUsers:
		return "Accounts, groups, authorized keys and sudo rules"
	case rolePackageSources:
		return "What the package manager reads: sources, keys and settings"
	case roleSystem:
		return "Kernel settings, cron files, mounts and swap files"
	case roleSSHServer:
		return "The SSH server's configuration, tested before it takes effect"
	case roleFirewall:
		return "Firewall rules and settings, set after the SSH server"
	case roleFiles:
		return "Configuration files changed or added on the hosts"
	case roleCheckouts:
		return "Version-control checkouts, cloned at the commit each host is at"
	}
	return "The " + role + " service: its package, files and state"
}

func roleComment(role string) string {
	c := roleDescription(role) + ", as Lemano last saw them."
	if role == roleSystem || role == roleFiles {
		c += "\nFiles that describe one machine (host name, hosts, fstab) are\nnever shared: they are written per host from host_files/."
	}
	return c
}

// hostTasks returns the tasks a host runs in a role, one per item, with
// the arguments a check reads.
func hostTasks(role string, h *hostExport, shared []fileItem, hostFiles, hostSecrets []any, lists map[string][]any) []TaskResult {
	var out []TaskResult
	add := func(action string, args map[string]string) {
		out = append(out, TaskResult{Name: role, Action: action, Args: args, Role: role})
	}
	for _, l := range [][]any{lists["names"], lists["packages"]} {
		if len(l) > 0 {
			names := make([]string, len(l))
			for i, p := range l {
				names[i] = fmt.Sprint(p)
			}
			add("ansible.builtin.package", map[string]string{"name": strings.Join(names, ",")})
		}
	}
	for _, r := range append(append([]any{}, lists["ufw_rules"]...), lists["ufw_policies"]...) {
		args := map[string]string{}
		for k, v := range r.(map[string]any) {
			if k == "port" {
				k = "to_port"
			}
			args[k] = fmt.Sprint(v)
		}
		add("community.general.ufw", args)
	}
	for _, r := range lists["firewalld_rules"] {
		args := map[string]string{"state": "enabled"}
		for k, v := range r.(map[string]any) {
			args[k] = fmt.Sprint(v)
		}
		add("ansible.posix.firewalld", args)
	}
	for _, g := range lists["groups"] {
		add("ansible.builtin.group", map[string]string{"name": fmt.Sprint(g.(map[string]any)["name"])})
	}
	for _, u := range lists["accounts"] {
		add("ansible.builtin.user", map[string]string{"name": fmt.Sprint(u.(map[string]any)["name"])})
	}
	for _, d := range lists["dirs"] {
		add("ansible.builtin.file", map[string]string{"path": fmt.Sprint(d.(map[string]any)["path"])})
	}
	mine := map[string]bool{}
	for _, f := range h.roles[role].files {
		mine[f.Path] = true
	}
	for _, f := range shared {
		if mine[f.Path] {
			add("ansible.builtin.copy", map[string]string{"dest": f.Path})
		}
	}
	for _, l := range [][]any{hostFiles, hostSecrets} {
		for _, f := range l {
			add("ansible.builtin.copy", map[string]string{"dest": fmt.Sprint(f.(map[string]any)["path"])})
		}
	}
	for _, m := range lists["checkouts"] {
		add("ansible.builtin.git", map[string]string{"dest": fmt.Sprint(m.(map[string]any)["dest"])})
	}
	for _, m := range lists["mounts"] {
		add("ansible.posix.mount", map[string]string{"path": fmt.Sprint(m.(map[string]any)["path"])})
	}
	for _, m := range lists["swaps"] {
		add("ansible.posix.mount", map[string]string{"path": "none", "src": fmt.Sprint(m.(map[string]any)["path"]), "fstype": "swap"})
	}
	if s := h.roles[role].service; s != nil {
		add("ansible.builtin.systemd_service", map[string]string{"name": strings.TrimSuffix(s.Unit, ".service")})
	}
	return out
}

// becomeCheck is the variable that holds the result of the play's first
// task, and needsTTY is true when that task failed because sudo on the
// host requires a terminal (sudoers' requiretty), whose message is
// "sorry, you must have a tty to run sudo".
const (
	becomeCheck = "export_become_check"
	needsTTY    = "'must have a tty' in ((" + becomeCheck + ".module_stderr | default('')) ~ (" + becomeCheck + ".msg | default('')))"
)

// becomeCheckTasks are the play's first tasks. With pipelining, sudo runs
// without a terminal, which a host whose sudoers requires one refuses.
// The first task runs a module with privilege; where sudo refuses it for
// that reason, pipelining is turned off for that host alone, for the rest
// of the run, and a line says so. Any other failure stops the host as it
// would without the check. Facts are gathered after it.
func becomeCheckTasks() []any {
	always := kv{"tags", "always"}
	return []any{
		omap{{"name", "Check that sudo works with pipelining"},
			{"ansible.builtin.ping", omap{}},
			{"register", becomeCheck},
			{"failed_when", []any{becomeCheck + ".failed | default(false)", "not (" + needsTTY + ")"}},
			always},
		omap{{"name", "Turn pipelining off where sudo needs a terminal"},
			{"ansible.builtin.set_fact", omap{{"ansible_pipelining", false}}},
			{"when", needsTTY},
			always},
		omap{{"name", "Say that pipelining is off"},
			{"ansible.builtin.debug", omap{{"msg", "Pipelining is off for {{ inventory_hostname }}: its sudo requires a terminal (requiretty)."}}},
			{"when", needsTTY},
			always},
		omap{{"name", "Gather facts"}, {"ansible.builtin.setup", omap{}}, always},
	}
}

// ansibleCfg keeps Ansible's default SSH arguments (compression and a shared
// connection) and adds keepalives: an idle or address-translated connection
// stays open, and a dead one ends the task with an error in about a minute
// instead of waiting for a result that never comes. It also forces handlers:
// by default a failure later in the play skips the handlers already
// notified, and a run repeated after it finds the files in place, notifies
// nothing, and leaves a service on its old configuration. Pipelining sends
// each module on the connection's standard input instead of copying it to
// a temporary file first, which leaves about a third of the SSH operations
// per task; over a slow link those operations are most of a play's time.
// It needs sudo without requiretty on the managed hosts, the default of
// current Debian, Ubuntu and RHEL-family releases; the play turns it off
// by itself on a host whose sudo requires a terminal (becomeCheckTasks).
const ansibleCfg = "# Written by lemano ansible export. Ansible reads it when you run it from this\n" +
	"# folder, unless ANSIBLE_CONFIG names another file.\n" +
	"[defaults]\n" +
	"force_handlers = True\n" +
	"\n" +
	"[ssh_connection]\n" +
	"ssh_args = -C -o ControlMaster=auto -o ControlPersist=60s -o ServerAliveInterval=15 -o ServerAliveCountMax=4\n" +
	"# Sends modules over the open connection instead of copying them first.\n" +
	"# The play turns it off for a host whose sudo requires a terminal; see README.md.\n" +
	"pipelining = True\n"

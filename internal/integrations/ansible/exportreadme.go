// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/opafra/lemano/internal/files"
)

// sourceSection says which system, release and architecture each host's
// project comes from, and what the project does not promise on another.
func sourceSection(w func(string, ...any), plans []*hostExport) {
	wrote := false
	for _, h := range plans {
		if f := h.host.Facts; f != nil && f.OS != nil {
			if !wrote {
				w("## Where it comes from\n\n")
				wrote = true
			}
			codename := ""
			if f.OS.VersionCodename != "" {
				codename = ", " + f.OS.VersionCodename
			}
			w("- %s: %s (`%s` %s%s), architecture `%s`\n", h.host.Host, f.OS.PrettyName, f.OS.ID, f.OS.VersionID, codename, f.Arch)
		}
	}
	if !wrote {
		return
	}
	w("\nThe project can be applied to a machine of another release or of another\n")
	w("architecture of the same family. The first task of the play shows both when\n")
	w("they differ. What follows the machine:\n\n")
	w("- The sources of the distribution itself are not copied: the new machine\n")
	w("  keeps those its image came with. If you changed one by hand, change it\n")
	w("  again on the new machine.\n")
	w("- In the other package sources, a suite that names the release the host runs\n")
	w("  (or that release and a suffix, such as `-updates`) is written with the new\n")
	w("  machine's release, and an architecture list that names only the exported\n")
	w("  host's architecture is dropped. Anything else stays as it was exported.\n\n")
	w("What cannot be promised:\n\n")
	w("- A third-party repository may not publish packages for the new release or\n")
	w("  the new architecture: the package manager then reports the missing\n")
	w("  packages or the missing index.\n")
	w("- A compiled program (for example under `/usr/local`) runs on the CPU\n")
	w("  architecture it was built for only. Such programs are not exported.\n")
	w("- Package versions: with `--pin-versions` the versions exist only on the\n")
	w("  release they come from.\n")
	w("- A move between families (for example Ubuntu to Rocky) is not supported.\n\n")
}

// sshSection says what happens to the play's own connection when the
// exported SSH port is not the one the machine listens on now.
func sshSection(w func(string, ...any), plans []*hostExport) {
	var lines []string
	rhel := false
	for _, h := range plans {
		ports, _ := sshPorts(h.host.Facts)
		custom := false
		var s []string
		for _, p := range ports {
			s = append(s, fmt.Sprint(p))
			custom = custom || p != 22
		}
		if !custom {
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s: %s\n", h.host.Host, strings.Join(s, ", ")))
		rhel = rhel || h.host.Facts.Family == "rhel"
	}
	if len(lines) == 0 {
		return
	}
	w("## The SSH port\n\nThe SSH server of the exported hosts listens on:\n\n%s\n", strings.Join(lines, ""))
	w("On a new machine that listens elsewhere, connect the first run to the port\n")
	w("it has now. The play tests the configuration, moves the server to the port\n")
	w("above, checks that it listens there, and then enables the firewall. It keeps\n")
	w("working over the connection it already has. Afterwards the old port is\n")
	w("closed: set `ansible_port` in your inventory to the new one, and accept the\n")
	w("host key for that port (OpenSSH records a host key per port). If the\n")
	w("connection drops during the first run, do the same and run the play again.\n\n")
	if rhel {
		w("With SELinux enforcing, sshd can bind only ports labelled `ssh_port_t`:\n")
		w("before the first run, label the port (`semanage port -a -t ssh_port_t -p tcp\n")
		w("PORT`). Lemano does not read these labels.\n\n")
	}
}

// readme writes the project's README: how to run it, what each role
// holds, the secrets to provide and what was not exported.
func readme(plans []*hostExport, roleHosts map[string][]*hostExport, sum ExportSummary, posix bool) []byte {
	var b strings.Builder
	w := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	w("# Ansible project of %s\n\n", strings.Join(sum.Hosts, ", "))
	w("Written by `lemano ansible export` from what Lemano last read on each host:\n\n")
	for _, h := range plans {
		w("- %s: target %s, generation %d\n", h.host.Host, h.host.Objects.Target, h.host.Objects.Generation)
	}
	w("\nThe files are plain Ansible: edit them as your own.\n\n")
	w("## Run it\n\nSee what it would change first, then apply it:\n\n```\n")
	if posix {
		w("ansible-galaxy collection install -r requirements.yml\n")
	}
	vault := ""
	if sum.Vaulted {
		vault = " --ask-vault-pass"
	}
	w("ansible-playbook -i inventory.yml site.yml --check --diff%s\n", vault)
	w("ansible-playbook -i inventory.yml site.yml%s\n```\n\n", vault)
	w("`ansible.cfg` keeps Ansible's default SSH arguments and adds keepalives, so a\n")
	w("connection that goes quiet stays open and a dead one fails in about a minute.\n")
	w("Ansible uses it when you run it from this folder; a file named by\n")
	w("`ANSIBLE_CONFIG` takes precedence, and then your own settings apply.\n")
	w("It also runs the handlers a task has already notified when a later task\n")
	w("fails, so a service whose file was written is restarted even then: a run\n")
	w("repeated after a failure finds the file in place and would not restart it.\n")
	w("It turns on pipelining: Ansible sends each module over the open SSH\n")
	w("connection instead of copying it to the host first, which saves several\n")
	w("round trips per task on a slow network. Pipelining needs sudo without\n")
	w("`requiretty` on the hosts, as Debian, Ubuntu and the RHEL family ship it.\n")
	w("On a host whose sudo requires a terminal, the play's first task finds it,\n")
	w("turns pipelining off for that host alone, and says so; the run goes on.\n")
	w("If a task fails with a lost connection (the host is unreachable or the\n")
	w("connection timed out), run the play again: it is safe to repeat, and the\n")
	w("tasks already done report no change.\n\n")
	w("Each role has the tag `role_NAME`: `--tags role_users` applies the users role alone.\n")
	w("To apply the project to another machine, give an inventory that names it\n")
	w("with the exported host's name: host_vars/ and host_files/ are found beside\n")
	w("site.yml.\n\n")
	w("`--check` writes nothing, so on a new machine a task can fail only because\n")
	w("what an earlier task would have done is not there yet (a package from a\n")
	w("source not yet written, a group from a package), or because a variable below\n")
	w("is not defined yet. Those failures are shown and counted as ignored; a real\n")
	w("run stops at any failure.\n\n")
	sourceSection(w, plans)
	sshSection(w, plans)
	dataSection(w, plans)
	homesSection(w, plans)
	checkoutsSection(w, plans)

	w("## Roles\n\n| Role | What it holds | Hosts |\n|---|---|---|\n")
	for _, role := range sum.Roles {
		var hs []string
		for _, h := range roleHosts[role] {
			hs = append(hs, h.host.Host)
		}
		w("| %s | %s | %s |\n", role, roleDescription(role), strings.Join(hs, ", "))
	}
	w("\nWhat every host of a role shares is in the role (`files/`, `defaults/main.yml`).\n")
	w("What differs between hosts is in `host_vars/HOST.yml` and `host_files/HOST/`.\n")
	w("Files that describe one machine (host name, hosts, fstab) always stay per\n")
	w("host. The network configuration is not exported: it names the hardware and\n")
	w("addresses of one machine and could cut another off the network.\n\n")
	orderSection(w, sum)

	w("## Secrets\n\n")
	if len(sum.Secrets) == 0 {
		w("No file that may hold secrets was exported.\n\n")
	} else {
		w("The content of a file that only some users can read, or that holds keys,\n")
		w("commands or sudo rules, is never written in plain text.\n\n")
		if sum.Vaulted {
			w("Each such content is written in `host_vars/HOST.yml` as an Ansible Vault\n")
			w("value (`!vault`), encrypted with the password given to the export. Run\n")
			w("the playbook with `--ask-vault-pass` or `--vault-password-file`.\n\n")
		} else {
			w("Each such content is a variable you define. Until you do, the play stops\n")
			w("at the task that needs it, with a message that names the file. Define\n")
			w("each one for the hosts listed, for example in `host_vars/HOST.yml` as a\n")
			w("value encrypted with `ansible-vault encrypt_string`, or export again with\n")
			w("`--with-secrets` to have them written encrypted.\n\n")
		}
		w("These are real configuration files (the firewall and the SSH server\n")
		w("among them), not only keys: a wrong value changes how the server behaves.\n")
		w("A default filled in just to get past the play silently loses the\n")
		w("original. For a faithful move, export with `--with-secrets`.\n\n")
		w("| Variable | File | Hosts |\n|---|---|---|\n")
		for _, s := range sum.Secrets {
			w("| `%s` | %s | %s |\n", s.Name, s.Path, strings.Join(s.Hosts, ", "))
		}
		w("\n")
	}
	w("Passwords are not exported: Lemano never holds them. The accounts keep the\n")
	w("password they have, or none on a new machine: set it yourself.\n\n")

	w("## Not exported\n\n")
	if len(sum.NotExported) == 0 {
		w("Nothing was left out.\n")
		return []byte(b.String())
	}
	section := func(title, intro string, keep func(NotExported) bool) {
		var lines []string
		for _, n := range sum.NotExported {
			if keep(n) {
				lines = append(lines, fmt.Sprintf("- %s: %s: %s\n", n.Host, n.ID, n.Why))
			}
		}
		if len(lines) == 0 {
			return
		}
		w("### %s\n\n", title)
		if intro != "" {
			w("%s\n\n", intro)
		}
		w("%s\n", strings.Join(lines, ""))
	}
	section("Packages installed from local files",
		"No repository can install these: install them from their files yourself.",
		func(n NotExported) bool { return n.Why == NotExportedLocalPackage })
	section("Files to copy by hand",
		"Lemano does not keep the content of these files (too large, binary, or\nexcluded by the target), or does not read them: copy them from the host.\nA compiled program runs only on the CPU architecture it was built for.",
		func(n NotExported) bool { return n.Copy })
	section("Other objects", "",
		func(n NotExported) bool { return !n.Copy && n.Why != NotExportedLocalPackage })
	return []byte(b.String())
}

// containersOf returns, for one host, the names of the containers Lemano
// read bind mounts of, and the compose projects (clusters) they belong to.
func containersOf(h *hostExport) (names, projects []string) {
	seenN, seenP := map[string]bool{}, map[string]bool{}
	for id, o := range h.byID {
		if !strings.HasPrefix(id, "ContainerMount/") {
			continue
		}
		if n := statusString(o, "container"); n != "" && !seenN[n] {
			seenN[n] = true
			names = append(names, n)
		}
		if p := statusString(o, "project"); p != "" && !seenP[p] {
			seenP[p] = true
			projects = append(projects, p)
		}
	}
	sort.Strings(names)
	sort.Strings(projects)
	return names, projects
}

// containerCount is how many containers a host runs, from the fresh read,
// or else how many Lemano has bind-mount records of.
func containerCount(h *hostExport) int {
	if c := h.host.Containers; c != nil {
		return c.Running
	}
	n, _ := containersOf(h)
	return len(n)
}

// checkoutsSection says what the checkouts need on the new machine. The
// clone runs there, as the play's account, so that machine needs access to
// each repository. The addresses are not repeated here: one may carry a
// token.
func checkoutsSection(w func(string, ...any), plans []*hostExport) {
	var lines []string
	for _, h := range plans {
		r := h.roles[roleCheckouts]
		if r == nil {
			continue
		}
		for _, c := range r.lists["checkouts"] {
			lines = append(lines, fmt.Sprintf("- %s: %v\n", h.host.Host, c.(map[string]any)["dest"]))
		}
	}
	if len(lines) == 0 {
		return
	}
	w("## Checkouts\n\nThe checkouts role clones each repository on the host itself, at the\ncommit the exported host is at:\n\n%s\n", strings.Join(lines, ""))
	w("The clone runs on the new machine, as the account the play uses there,\n")
	w("so that machine needs access to each repository before the run: a deploy\n")
	w("key or credentials for a private repository, and for an SSH address\n")
	w("(`git@...`) the server's host key in `known_hosts` (the `git` module\n")
	w("refuses an unknown one). Without them the clone fails and the run stops\n")
	w("there: give the access first, or leave the checkouts out with\n")
	w("`--skip-tags role_checkouts` and clone them yourself.\n\n")
}

// dataSection says what the project does not move: the containers a host
// runs, their cluster, volumes and networks, and the data of applications.
func dataSection(w func(string, ...any), plans []*hostExport) {
	w("## Application data\n\n")
	found, unknown := false, false
	for _, h := range plans {
		c := h.host.Containers
		names, projects := containersOf(h)
		switch {
		case c != nil && (c.Running > 0 || c.Volumes > 0):
			found = true
			list := strings.Join(c.Images, ", ")
			if c.MoreImages > 0 {
				list += fmt.Sprintf(" and %d more", c.MoreImages)
			}
			w("- %s (%s): %d running containers", h.host.Host, c.Engine, c.Running)
			if list != "" {
				w(" from the images %s", list)
			}
			if len(c.Groups) > 0 {
				w(", in the groups %s", strings.Join(c.Groups, ", "))
			}
			if c.Cluster {
				w(", the engine is a member of a cluster")
			}
			w("; %d named volumes, %d networks\n", c.Volumes, c.Networks)
		case len(names) > 0:
			found = true
			list := strings.Join(names, ", ")
			if len(names) > 10 {
				list = strings.Join(names[:10], ", ") + fmt.Sprintf(" and %d more", len(names)-10)
			}
			w("- %s: %d containers with folders mounted from the host (%s)", h.host.Host, len(names), list)
			if len(projects) > 0 {
				w(", in the groups %s", strings.Join(projects, ", "))
			}
			w("\n")
		case c == nil && !h.host.ContainersRead:
			unknown = true
		}
	}
	if !found {
		if unknown {
			w("The containers of the hosts were not read (`--no-refresh`): this is not known.\n")
			w("Lemano moves configuration, not application data.\n\n")
			return
		}
		w("Lemano moves configuration, not application data.\n\n")
		return
	}
	w("\nThe containers above are not recreated, and their data (databases,\n")
	w("volumes, uploads) is not moved: each needs its own backup and restore.\n")
	w("The ports these applications listen on will not answer on a new machine\n")
	w("until you have restored them.\n\n")
}

// orderSection says in which order the services start, and which could
// not be ordered.
func orderSection(w func(string, ...any), sum ExportSummary) {
	if !slices.ContainsFunc(sum.Roles, func(r string) bool { return !configRole(r) }) {
		return
	}
	w("A service's role installs its package, writes its files and sets whether\n")
	w("it starts at boot. Starting or stopping it waits for the end of the play\n")
	w("(`tasks/start.yml`, run from `post_tasks` in `site.yml`), once every role\n")
	w("has run, the firewall's included: as at boot, a service starts once what\n")
	w("it reads is in place. The services start in the order of their units\n")
	w("(`After=`, or the other units' `Before=`) on the hosts. Until then, a\n")
	w("changed file restarts a service only if it is running.\n\n")
	if len(sum.OrderedByName) == 0 {
		return
	}
	w("These services start in the order of their names instead, because\n")
	w("Lemano's records of a host hold no order between its services (they\n")
	w("were read by an older version: read the host again and export again),\n")
	w("or because their units are ordered in a cycle. Check that each one\n")
	w("comes after what it needs:\n\n")
	for _, r := range sum.OrderedByName {
		w("- %s\n", r)
	}
	w("\n")
}

// homesSection says which users' own files (in their homes) were not
// read, and so are not moved, and how to read them.
func homesSection(w func(string, ...any), plans []*hostExport) {
	var lines []string
	for _, h := range plans {
		items := h.host.Objects.Items
		read := map[string]bool{}
		for i := range items {
			if items[i].Kind == "File" && statusString(&items[i], "type") == "file" &&
				!files.HoldsSecrets(items[i].ID) && files.RefusedName(items[i].ID) == "" {
				read[items[i].ID] = true
			}
		}
		var users []string
		for i := range items {
			it := &items[i]
			if system, ok := statusBool(it, "system"); it.Kind != "User" || !ok || system {
				continue
			}
			home := statusString(it, "home")
			if !strings.HasPrefix(home, "/") || home == "/" {
				continue
			}
			found := false
			for p := range read {
				if strings.HasPrefix(p, home+"/") {
					found = true
					break
				}
			}
			if !found {
				users = append(users, it.ID)
			}
		}
		if len(users) > 0 {
			slices.Sort(users)
			lines = append(lines, fmt.Sprintf("- %s: %s\n", h.host.Host, strings.Join(users, ", ")))
		}
	}
	if len(lines) == 0 {
		return
	}
	w("## Users' own files\n\nThe files in these users' homes (shell settings, `~/.ssh/config` and\nthe like) were not read, so they are not moved:\n\n%s\n", strings.Join(lines, ""))
	w("To move them, name the users in `spec.discovery.userFiles` in the target\n")
	w("file, or in the inventory variable `lemano_user_files` (or add paths to\n")
	w("`spec.discovery.includePaths`), read the host again\n")
	w("and export again. Private keys, command\n")
	w("histories and other files that hold credentials are never read: move or\n")
	w("replace them by hand.\n\n")
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"strings"
)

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
	w("Each role has the tag `role_NAME`: `--tags role_users` applies the users role alone.\n")
	w("To apply the project to another machine, give an inventory that names it\n")
	w("with the exported host's name: host_vars/ and host_files/ are found beside\n")
	w("site.yml.\n\n")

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
	w("Files that describe one machine (host name, hosts, network configuration,\n")
	w("fstab) always stay per host.\n\n")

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
			w("at the task that needs it, with a message that names the variable. Define\n")
			w("each one for the hosts listed, for example in `host_vars/HOST.yml` as a\n")
			w("value encrypted with `ansible-vault encrypt_string`, or export again with\n")
			w("`--with-secrets` to have them written encrypted.\n\n")
		}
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
		"Lemano does not keep the content of these files (too large, binary, or\nexcluded by the target): copy them from the host.",
		func(n NotExported) bool { return n.Copy })
	section("Other objects", "",
		func(n NotExported) bool { return !n.Copy && n.Why != NotExportedLocalPackage })
	return []byte(b.String())
}

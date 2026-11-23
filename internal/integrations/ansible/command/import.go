// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) importCommand() *cobra.Command {
	var (
		inventories []string
		limit       string
		vault       vaultFlags
		fromJSON    string
		out         string
		prune       bool
		output      string
	)
	cmd := &cobra.Command{
		Use:   "import [-i INVENTORY]... [--limit PATTERN] [--out FILE] [--prune]",
		Short: "Turn the hosts of an Ansible inventory into targets",
		Long: `Read an Ansible inventory and turn each host into a target. Without --out the
targets are printed, as a preview, and nothing is written; with --out FILE
they are written to that one file.

The inventory is read by Ansible itself, which must be installed:
ansible-inventory --list gives the hosts and groups, and ansible evaluates
the connection variables of each host, templates rendered and vault values
decrypted with your own settings (ansible.cfg, ANSIBLE_* variables, vault
password files), without connecting to any host. So lemano has no inventory
parser of its own, and no host is skipped for a template or a vault value.
-i, --limit, --vault-id and --vault-password-file are passed to Ansible as
they are (without -i, Ansible's own default applies; without a vault option,
ANSIBLE_VAULT_PASSWORD_FILE and ansible.cfg). Evaluating runs the lookups and filters your inventory
contains, on this machine, as any use of it does. Settings Ansible applies
to every host from its configuration (remote user, private key file, port,
timeout, ssh_common_args and ssh_extra_args) are used when a host does not
set them; a variable of the inventory wins. Without Ansible on this machine,
the best way is to run the import where it is installed and copy the target
file it generates, which holds the final values and no password. A saved
output can be read here, but templates and vault values in it cannot be
resolved, and the hosts that have them are listed as not imported:

  ansible-inventory --list > inventory.json
  lemano ansible import --from-json inventory.json

What each host maps to:
  name           the inventory name, made a valid target name when it is not
                 one: lowercase, other characters as '-'; a host renamed
                 this way keeps its inventory name in the label
                 ansible.lemano.host, and two names that give the same
                 target name get a short hash of their own name
  host           ansible_host, else the inventory name
  port, user     ansible_port, ansible_user
  credential     ansible_ssh_private_key_file, as a file: reference
  timeouts       ansible_ssh_timeout or Ansible's timeout setting, as the
                 connect limit when it is not 10 seconds, the default; the
                 limit on an open connection is not imported
  timeouts       ansible_ssh_timeout or Ansible's timeout setting, as the
                 connect limit when it is not 10 seconds, the default; the
                 limit on an open connection is not imported
  proxyJump      -J or -o ProxyJump in ansible_ssh_common_args or
                 ansible_ssh_extra_args
  proxyCommand   -o ProxyCommand in the same arguments; it runs on this
                 machine when the target is reached
  privilege      user when ansible_become is false or ansible_become_method
                 is not sudo
  discovery      lemano_user_files (users, preset, paths) as
                 spec.discovery.userFiles
  labels        ansible.lemano.GROUP=true for each group the host is in,
                 directly or through a child group (not all or ungrouped),
                 so that lemano discover -l ansible.lemano.web=true selects
                 by group

Passwords are never stored and never read by the import. When the inventory
is read by Ansible itself, a host that sets ansible_password (or
ansible_ssh_pass, ansible_ssh_password) gets the target field password, and
one that sets ansible_become_password (or ansible_become_pass,
ansible_sudo_pass) gets sudoPassword, each as the reference
ansible://HOST?config=FILE&inventory=SOURCE: it names the host, the Ansible
configuration file in effect and the inventory (paths relative to the target
file), and Ansible is asked for the value each time a login or sudo needs
it, with that configuration and your vault settings, from any folder. The
report says so, in a line of its own. Other password variables
(ansible_sudo_password, ansible_su_pass, a key passphrase), a host name
Ansible would read as a pattern and a saved output (--from-json), which
cannot be asked again, are named in a warning instead, with the host, and
their values are not asked for. A ProxyCommand that looks like it holds a
password is not imported, with a warning. A host that is not reached over
SSH is left out; a host whose values Ansible cannot evaluate or a target
cannot hold is listed with the reason, and is kept as it is in the file
when an earlier import wrote it. SSH options other than the two proxy
options are listed as not imported; the host key options (such as
StrictHostKeyChecking) are ignored, as lemano pins and checks every host
key itself.

The file starts with a marker line, and the next import rewrites it: new
hosts are added, changed ones updated, and hosts that are gone from the
inventory are reported and stay in the file unless --prune drops them. A
file without the marker is never touched. A target name that another target
file under the same directory declares stops the import before anything is
written. Nothing is written when nothing would change.

Exit code 7 (partial) when at least one host could not be imported, after
everything was printed and, with --out, written. Hosts not reached over SSH
are not a failure and do not change the exit code.`,
		Example: `  lemano ansible import -i inventories/prod/hosts.yml
  lemano ansible import -i inventories/prod/hosts.yml --out targets/prod.yaml
  lemano ansible import -i hosts.ini --limit 'web:&eu' --out targets/web-eu.yaml
  lemano ansible import --from-json inventory.json --out targets/all.yaml --prune`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkOutput(output); err != nil {
				return err
			}
			if fromJSON != "" && (len(inventories) > 0 || limit != "" || len(vault.ids)+len(vault.files) > 0) {
				return usagef("--from-json reads a saved inventory: give it without -i, --limit and vault options")
			}
			if prune && out == "" {
				return usagef("--prune drops hosts from the file given with --out; a preview writes nothing")
			}
			rep, err := a.opts.Import(cmd.Context(), ImportRequest{
				Inventories:        inventories,
				Limit:              limit,
				VaultIDs:           vault.ids,
				VaultPasswordFiles: vault.files,
				FromJSON:           fromJSON,
				Out:                out,
				Prune:              prune,
			})
			if err != nil {
				return err
			}
			switch {
			case output != outputTable:
				err = printObject(cmd.OutOrStdout(), output, rep)
			case rep.Out == "":
				// A preview: the targets on standard output, so that they
				// can be piped or redirected, the report beside them.
				if _, err = io.WriteString(cmd.OutOrStdout(), rep.Content); err == nil {
					err = printImport(cmd.ErrOrStderr(), rep)
				}
			default:
				err = printImport(cmd.OutOrStdout(), rep)
			}
			if err != nil {
				return err
			}
			// Everything is printed and written first. A host that could
			// not be imported is a partial result, as a partial pass is.
			if slices.ContainsFunc(rep.Skipped, func(s ImportSkip) bool { return s.Kind != ImportSkipNotSSH }) {
				return &exitError{code: ExitPartial}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringArrayVarP(&inventories, "inventory", "i", nil, "an inventory file, directory or host list, as ansible-inventory -i takes it (repeatable)")
	f.StringVar(&limit, "limit", "", "only the hosts matching this Ansible pattern, as ansible-inventory --limit takes it")
	vault.register(f)
	f.StringVar(&fromJSON, "from-json", "", "read the output of ansible-inventory --list saved in this file; nothing is run, and templates and vault values stay unresolved")
	f.StringVar(&out, "out", "", "write the targets to this file; an import rewrites it and never touches a file it did not generate (without it, print them)")
	f.BoolVar(&prune, "prune", false, "drop from the file the hosts that are gone from the inventory")
	addOutputFlag(cmd, &output)
	return cmd
}

// maxListed is how many names a line of the report lists before "and N
// more".
const maxListed = 8

// maxRows is how many rows of a list the report prints before "and N more";
// -o json has them all.
const maxRows = 25

func printImport(w io.Writer, r *ImportResponse) error {
	p := &printer{w: w}
	if r.Out == "" {
		p.linef("Preview: %d targets from the %d hosts of the inventory; nothing was written (give --out FILE to write them)",
			len(r.Added), r.Hosts)
	} else {
		verb := "Wrote"
		if !r.Written {
			verb = "Left unchanged"
		}
		p.linef("%s %s: %d added, %d updated, %d unchanged, %d gone from the inventory (%d hosts in the inventory)",
			verb, r.Out, len(r.Added), len(r.Updated), len(r.Unchanged), len(r.Removed), r.Hosts)
		p.names("added", r.Added)
		p.names("updated", r.Updated)
		if len(r.Removed) > 0 {
			fate := "kept in the file; --prune drops them"
			if r.Pruned {
				fate = "dropped from the file"
			}
			p.names("gone from the inventory ("+fate+")", r.Removed)
		}
		p.names("kept as they are: still in the inventory, not imported this time", r.Retained)
	}

	if len(r.Renamed) > 0 {
		p.linef("\nnames changed to valid target names (%d):", len(r.Renamed))
		for i, n := range r.Renamed {
			if i == maxRows {
				p.linef("  and %d more", len(r.Renamed)-i)
				break
			}
			where := "in the label ansible.lemano.host"
			if !n.Label {
				where = "in a comment: it cannot be a label value"
			}
			p.linef("  %s -> %s (%s; inventory name %s)", n.Inventory, n.Name, n.Reason, where)
		}
	}
	var notSSH, failed []ImportSkip
	for _, s := range r.Skipped {
		if s.Kind == ImportSkipNotSSH {
			notSSH = append(notSSH, s)
		} else {
			failed = append(failed, s)
		}
	}
	printSkips(p, "not reached over SSH, so not targets", notSSH)
	printSkips(p, "could not be imported: fix the inventory, or the value named", failed)
	if len(r.BadGroups) > 0 {
		p.linef("\ngroups that cannot be a label, left out of the labels (%d):", len(r.BadGroups))
		for _, g := range r.BadGroups {
			p.linef("  %s (%s): %s", g.Group, hostCount(g.Hosts), g.Reason)
		}
	}
	if len(r.Referenced) > 0 {
		p.linef("\nin the targets as ansible:// references:")
		refs := make([]ImportWarning, len(r.Referenced))
		for i, ref := range r.Referenced {
			refs[i] = ImportWarning(ref)
		}
		printByVariable(p, refs)
	}
	if len(r.Warnings) > 0 {
		p.linef("\nnot stored or not imported:")
		printByVariable(p, r.Warnings)
	}
	if len(r.Unchecked) > 0 {
		p.linef("\nnot checked for name conflicts, because they do not load (%d):", len(r.Unchecked))
		for _, u := range r.Unchecked {
			p.linef("  %s", u)
		}
	}
	if r.Written && len(r.Added)+len(r.Updated) > 0 {
		p.linef("\nEach host's key is pinned the first time it is discovered: lemano discover -f %s", r.Out)
	}
	return p.err
}

// printByVariable lists the variables of the warnings with their message,
// each once, with the hosts it applies to.
func printByVariable(p *printer, warnings []ImportWarning) {
	type key struct{ variable, message string }
	hosts := map[key][]string{}
	var order []key
	for _, wn := range warnings {
		k := key{wn.Variable, wn.Message}
		if _, seen := hosts[k]; !seen {
			order = append(order, k)
		}
		hosts[k] = append(hosts[k], wn.Host)
	}
	slices.SortFunc(order, func(a, b key) int { return strings.Compare(a.variable+a.message, b.variable+b.message) })
	for _, k := range order {
		p.linef("  %s: %s (%s)", k.variable, k.message, listed(hosts[k]))
	}
}

func printSkips(p *printer, title string, skips []ImportSkip) {
	if len(skips) == 0 {
		return
	}
	p.linef("\n%s (%d):", title, len(skips))
	for i, s := range skips {
		if i == maxRows {
			p.linef("  and %d more", len(skips)-i)
			break
		}
		p.linef("  %s: %s", s.Host, s.Reason)
	}
}

// printer writes lines and keeps the first error.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) linef(format string, args ...any) {
	if p.err != nil {
		return
	}
	_, p.err = fmt.Fprintf(p.w, format+"\n", args...)
}

func (p *printer) names(label string, names []string) {
	if len(names) > 0 {
		p.linef("  %s (%d): %s", label, len(names), listed(names))
	}
}

func hostCount(n int) string {
	if n == 1 {
		return "1 host"
	}
	return fmt.Sprintf("%d hosts", n)
}

// listed joins names, at most maxListed of them.
func listed(names []string) string {
	if len(names) <= maxListed {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:maxListed], ", "), len(names)-maxListed)
}

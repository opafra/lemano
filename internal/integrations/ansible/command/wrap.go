// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/internal/encode"
	"github.com/opafra/lemano/internal/sibling"
)

// valueFlags are the flags of lemano discover and lemano revert, and
// lemano's global flags, that take their value as the next argument.
var valueFlags = map[string]bool{
	"-o": true, "--output": true, "-l": true, "--selector": true, "--parallel": true,
	"--to": true, "--sysctl": true, "--reload": true, "--expect-plan": true,
	"--store": true, "--log-level": true, "--ssh-config": true,
}

// wrapArgs is a command line of lemano ansible discover or revert, split
// into what this program reads and what goes on to lemano.
type wrapArgs struct {
	// inventories are the -i values, as Ansible takes them; limit is the
	// --limit pattern.
	inventories []string
	limit       string
	// vaultIDs and vaultFiles are the --vault-id and --vault-password-file
	// values: Lemano reads the inventory with them, and lemano discover
	// and revert never see them.
	vaultIDs, vaultFiles []string
	// askVault is --ask-vault-pass: the password is asked for once.
	askVault bool
	// names are the positional arguments, and flags everything else, in
	// their order.
	names, flags []string
}

// splitWrapArgs takes the -i values out of args and separates the
// positional arguments from the flags to pass on. -f is refused: target
// files are built from the inventory here.
func splitWrapArgs(args []string, extra ...string) (wrapArgs, error) {
	var w wrapArgs
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, hasValue := strings.Cut(a, "=")
		switch {
		case a == "--":
			w.names = append(w.names, args[i+1:]...)
			return w, nil
		case name == "-i" || name == "--inventory":
			if !hasValue {
				if i+1 >= len(args) {
					return w, usagef("%s needs a value", name)
				}
				i++
				value = args[i] //nolint:gosec // G602: i+1 < len(args) is checked above
			}
			w.inventories = append(w.inventories, value)
		case name == "--limit":
			// Only the long form: -l keeps lemano's meaning, a label
			// selector.
			if !hasValue {
				if i+1 >= len(args) {
					return w, usagef("--limit needs a value")
				}
				i++
				value = args[i] //nolint:gosec // G602: i+1 < len(args) is checked above
			}
			w.limit = value
		case isAskFlag(a):
			w.askVault = true
		case name == "--vault-id" || name == "--vault-password-file" || name == "--vault-pass-file":
			if !hasValue {
				if i+1 >= len(args) {
					return w, usagef("%s needs a value", name)
				}
				i++
				value = args[i] //nolint:gosec // G602: i+1 < len(args) is checked above
			}
			if name == "--vault-id" {
				w.vaultIDs = append(w.vaultIDs, value)
			} else {
				w.vaultFiles = append(w.vaultFiles, value)
			}
		case strings.HasPrefix(a, "-i") && !strings.HasPrefix(a, "--"):
			w.inventories = append(w.inventories, a[2:])
		case name == "-f" || name == "--filename" || strings.HasPrefix(a, "-f") && !strings.HasPrefix(a, "--"):
			return w, usagef("-f names target files, which lemano ansible builds from the inventory: give -i INVENTORY, " +
				"or run lemano itself with -f")
		case strings.HasPrefix(a, "-"):
			w.flags = append(w.flags, a)
			if (valueFlags[a] || slices.Contains(extra, a)) && i+1 < len(args) {
				i++
				w.flags = append(w.flags, args[i])
			}
		default:
			w.names = append(w.names, a)
		}
	}
	return w, nil
}

func (a *app) wrapCommands() []*cobra.Command {
	discover := &cobra.Command{
		Use:   "discover [-i INVENTORY]... [HOST]... [lemano discover flags]",
		Short: "Run lemano discover on the hosts of an Ansible inventory",
		Example: `  lemano ansible discover -i inventories/prod/hosts.yml
  lemano ansible discover -i hosts.ini web1 web2
  lemano ansible discover -i hosts.ini --limit 'web:&eu' --detailed-exitcode
  lemano ansible discover -i hosts.ini --vault-password-file .vault-pass`,
		Long: `Run lemano discover on the hosts of an Ansible inventory, reached with
the inventory's own settings: the same as recording a playbook run does,
with no target file to keep. With -i, the inventory is read as Ansible
reads it (repeatable); without, Ansible's configured inventory is used.
With HOST names, only those hosts are read; without, every host of the
inventory. A host with no Lemano target gets one. The vault options of
ansible-playbook, --vault-id, --vault-password-file (both repeatable) and
--ask-vault-pass (-J), are given to every Ansible command below this
one, so that a vaulted group_vars file is read; ANSIBLE_VAULT_PASSWORD_FILE
and ansible.cfg apply as for Ansible, and are what a later lemano
discover or a timer uses. Every other flag goes to lemano discover,
whose output and exit code are this command's.

A host key Lemano has not pinned is checked against your known_hosts
files when they have the host. A host that neither has is refused (exit
code 4, with its fingerprint): check the fingerprint, then give
--accept-new-host-key to pin it. A changed key is always refused.`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runWrapped(cmd, "discover", args)
		},
	}
	revert := &cobra.Command{
		Use:   "revert [-i INVENTORY]... HOST --to SEQ [PATH]... [lemano revert flags]",
		Short: "Run lemano revert on a host of an Ansible inventory",
		Example: `  lemano ansible revert -i hosts.ini web1 --to 12 --dry-run
  lemano ansible revert -i hosts.ini web1 --to 12 /etc/nginx/nginx.conf
  lemano ansible revert -i hosts.ini web1 --to 12 --expect-plan hmac-sha256:3f0c...e9a1 --no-trial`,
		Long: `Run lemano revert on a host of an Ansible inventory, reached with the
inventory's own settings, with no target file to keep. --vault-id,
--vault-password-file and --ask-vault-pass (-J) are given to the Ansible
commands below this one. Every other flag but -i goes to lemano revert:
its preview, its question, its trial, its output and its exit code are
this command's.`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runWrapped(cmd, "revert", args)
		},
	}
	endTrial := &cobra.Command{
		Use:   "end-trial [-i INVENTORY]... HOST --undo|--keep [lemano target end-trial flags]",
		Short: "Run lemano target end-trial on a host of an Ansible inventory",
		Example: `  lemano ansible end-trial -i hosts.ini web1 --undo
  lemano ansible end-trial -i hosts.ini web1 --keep`,
		Long: `Run lemano target end-trial on a host of an Ansible inventory, reached
with the inventory's own settings, with no target file to keep: it ends a
revert's trial that was left unfinished, undoing it (--undo) or keeping
it (--keep). Every flag but -i goes to lemano target end-trial, whose
output and exit code are this command's.`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runWrapped(cmd, "end-trial", args)
		},
	}
	return []*cobra.Command{discover, revert, endTrial}
}

// runWrapped builds the target files of the hosts named in a private
// folder and runs lemano's own command on them.
func (a *app) runWrapped(cmd *cobra.Command, verb string, args []string) error {
	ctx := cmd.Context()
	for _, h := range args {
		if h == "-h" || h == "--help" {
			return cmd.Help()
		}
	}
	var extra []string
	if verb == "end-trial" {
		// Unlike revert's, end-trial's --trial takes a value.
		extra = []string{"--trial"}
	}
	w, err := splitWrapArgs(args, extra...)
	if err != nil {
		return err
	}
	var hosts []string // nil: every host of the inventory
	rest := w.names
	if verb != "discover" {
		if w.limit != "" {
			return usagef("--limit selects hosts for discover; %s takes one host", verb)
		}
		if len(w.names) == 0 {
			return usagef("%s needs a host", verb)
		}
		hosts, rest = w.names[:1], w.names[1:]
	} else if len(w.names) > 0 {
		hosts, rest = w.names, nil
	}

	vs, err := a.startVault(ctx, w.vaultIDs, w.vaultFiles, w.askVault)
	if err != nil {
		return err
	}
	defer vs.stop()

	c, err := a.recordClient()
	if err != nil {
		return storeError(err)
	}
	list, made, err := targetsOrNewStore(ctx, c)
	if err != nil {
		_ = c.Close()
		return storeError(err)
	}
	if made != nil {
		_, _ = fmt.Fprintf(a.opts.Stderr, "lemano ansible: created your Lemano store (%s) and its key (%s). Back up the key: without it this history cannot be read.\n", made.Store, made.Key)
	}
	cwd, _ := os.Getwd()
	plan, skipped, err := a.planFromInventory(ctx, RecordSource{Inventories: w.inventories, Cwd: cwd, Limit: w.limit, VaultIDs: w.vaultIDs, VaultPasswordFiles: vs.files}, hosts, list.Items)
	_ = c.Close()
	if err != nil {
		return err
	}
	for _, s := range withCauses(&RecordResponse{Hosts: skipped}).Hosts {
		msg := fmt.Sprintf("lemano ansible: %s not read: %s", s.Host, s.Reason)
		if s.Fix != "" {
			msg += "; " + s.Fix
		}
		_, _ = fmt.Fprintln(a.opts.Stderr, msg)
	}
	if len(plan) == 0 {
		return &exitError{code: ExitError, msg: "no host of the inventory can be read"}
	}
	dir, err := os.MkdirTemp("", "lemano-ansible-")
	if err != nil {
		return fmt.Errorf("make a folder for the targets: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var names []string
	for _, p := range plan {
		if err := writeTarget(dir, p.target, p.doc); err != nil {
			return err
		}
		names = append(names, p.target)
	}
	seedHostKeys(ctx, plan)
	for _, p := range plan {
		for _, n := range p.notes {
			_, _ = fmt.Fprintf(a.opts.Stderr, "lemano ansible: %s: %s\n", p.host, n)
		}
	}

	core := []string{verb, "-f", dir}
	if verb == "end-trial" {
		core = []string{"target", "end-trial", "-f", dir}
	}
	core = append(core, names...)
	core = append(core, rest...)
	core = append(core, w.flags...)
	if verb == "revert" {
		// The command that approves is this one, not the core's: the
		// target folder it runs on is gone when it returns.
		// It has no approval flag: the core adds the digest of the plan it
		// shows, in place of one the user gave.
		quoted := []string{"lemano", "ansible", "revert"}
		for _, arg := range encode.DropValueFlag(args, "--expect-plan") {
			quoted = append(quoted, encode.ShellQuote(arg))
		}
		core = append(core, "--approve-command", strings.Join(quoted, " "))
	}
	return a.runCore(ctx, core, vs.env)
}

// runCore runs lemano from the folder of this program, with this
// program's standard streams, and gives its exit code back.
func (a *app) runCore(ctx context.Context, args, env []string) error {
	if a.opts.RunCore != nil {
		return a.opts.RunCore(ctx, args, env)
	}
	folder, err := sibling.Folder()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(folder, "lemano"), args...) //nolint:gosec // lemano, installed beside this program
	cmd.Stdin, cmd.Stdout, cmd.Stderr = a.opts.Stdin, a.opts.Stdout, a.opts.Stderr
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	err = cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &exitError{code: ee.ExitCode()}
	}
	return err
}

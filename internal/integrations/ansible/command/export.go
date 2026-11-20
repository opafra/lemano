// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/exitcode"
	"github.com/opafra/lemano/internal/integrations/ansible"
	"github.com/opafra/lemano/internal/term"
)

// exportFlags are the flags of lemano ansible export.
type exportFlags struct {
	out, limit, output, vaultFile string
	inventories, vaultIDs         []string
	all, pin, withSecrets         bool
	noRefresh                     bool
	acceptNewHostKey              bool
}

// ExportReport is what an export prints with -o json or yaml.
type ExportReport struct {
	Out     string                `json:"out"`
	Summary ansible.ExportSummary `json:"summary"`
	// NotRead lists the hosts of the inventory that could not be
	// exported, and why.
	NotRead []RecordHostResult `json:"notRead,omitempty"`
}

func (a *app) exportCommand() *cobra.Command {
	var f exportFlags
	cmd := &cobra.Command{
		Use:   "export --out DIR [-i INVENTORY]... [--limit PATTERN] [flags]",
		Short: "Write an Ansible project from what Lemano last read on servers",
		Example: `  lemano ansible export --out ansible-project -i inventories/prod/hosts.yml
  lemano ansible export --out ansible-project -i hosts.ini --limit web1
  lemano ansible export --out ansible-project -i hosts.ini --with-secrets --vault-password-file .vault-pass`,
		Long: `Write a ready-to-run Ansible project into DIR from each host's latest
generation: roles, a playbook (site.yml), an inventory and a README.
The hosts are the inventory's (-i, repeatable; without, Ansible's
configured inventory), narrowed by --limit as Ansible takes it. A host
must have been read before (lemano ansible discover).

The roles are grouped by function, in the order they run: package_sources
(sources, keys), packages (installed by hand), users (accounts, groups,
authorized keys, sudo rules), checkouts, files (other configuration files
changed or added), one role per service whose unit or drop-in was written
on the host, system (kernel settings, cron files, network mounts, swap
files),
ssh_server and firewall, last since they can cut the play's connection.
By default only what matters on a host is exported, as lemano
ansible check lists it as forgotten; --all exports every object. Files
the system writes are never exported.

With several hosts, what they all share stays in the role; what differs
goes to host_vars/HOST.yml and host_files/HOST/. Host names and fstab
always stay per host. The network configuration (netplan, interfaces,
NetworkManager connections) is never exported: it names the hardware and
addresses of one machine, and is listed under "Not exported".

The content of a file that may hold secrets (one that only some users
can read, or that holds keys, commands or sudo rules) is never written in
plain text: it becomes a variable for you to define, listed in the
README. With --with-secrets it is written as an Ansible Vault value,
encrypted with a password asked without echo or read from
--vault-password-file. Passwords of accounts are never exported.

Packages installed from local files, mounts of a local disk, and files
whose content Lemano does not keep, are listed in the README.

Exit codes: 0 the project was written; 7 a host could not be exported
(the others were); 2 a usage error, such as an --out folder that is not
empty; 1 other errors.`,
		Args: exactArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runExport(cmd.Context(), f)
		},
	}
	cmd.Flags().StringVar(&f.out, "out", "", "the folder to write the project into: new or empty")
	cmd.Flags().StringArrayVarP(&f.inventories, "inventory", "i", nil, "an inventory, as Ansible takes it (repeatable)")
	cmd.Flags().StringVar(&f.limit, "limit", "", "the hosts to export, as ansible-playbook --limit takes it")
	cmd.Flags().BoolVar(&f.all, "all", false, "export every object, not only what matters on each host")
	cmd.Flags().BoolVar(&f.pin, "pin-versions", false, "pin each package to its installed version")
	cmd.Flags().BoolVar(&f.noRefresh, "no-refresh", false, "export each host's latest generation without reading the host first (nothing is then taken for part of the system image)")
	cmd.Flags().BoolVar(&f.acceptNewHostKey, "accept-new-host-key", false, "pin the key of a host that has none pinned and is not in your known_hosts files (without it, such a host is refused)")
	cmd.Flags().BoolVar(&f.withSecrets, "with-secrets", false, "write the content of files that may hold secrets as Ansible Vault values")
	cmd.Flags().StringVar(&f.vaultFile, "vault-password-file", "", "the file holding the vault password: it decrypts the inventory, and with --with-secrets encrypts the secrets written")
	cmd.Flags().StringArrayVar(&f.vaultIDs, "vault-id", nil, "the vault identity that decrypts the inventory, as ansible-playbook --vault-id takes it (repeatable)")
	addOutputFlag(cmd, &f.output)
	return cmd
}

// checkOutDir accepts a folder that does not exist or is empty.
func checkOutDir(dir string) error {
	if dir == "" {
		return usagef("export needs --out DIR")
	}
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return usagef("--out %s: %v", dir, err)
	case len(entries) > 0:
		return usagef("--out %s is not empty: give a new or empty folder, nothing is overwritten", dir)
	}
	return nil
}

// vaultPassword reads the vault password from a file, or asks for it
// twice without echo.
func (a *app) vaultPassword(file string) ([]byte, error) {
	if file != "" {
		b, err := os.ReadFile(file) //nolint:gosec // the file the operator names
		if err != nil {
			return nil, fmt.Errorf("read the vault password file: %w", err)
		}
		// The password is the file's content without its surrounding
		// white space, as Ansible reads a password file.
		pw := bytes.TrimSpace(b)
		if len(pw) == 0 {
			return nil, usagef("the vault password file %s is empty", file)
		}
		return pw, nil
	}
	read := a.opts.ReadPassword
	if read == nil {
		read = term.ReadPassword
	}
	pw, err := read("New vault password: ")
	if errors.Is(err, term.ErrNoTerminal) {
		return nil, usagef("no terminal to ask the vault password on: give --vault-password-file FILE")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: give --vault-password-file", err)
	}
	again, err := read("Confirm new vault password: ")
	if err != nil {
		return nil, err
	}
	defer clear(again)
	if !bytes.Equal(pw, again) {
		clear(pw)
		return nil, usagef("the vault passwords do not match")
	}
	if len(pw) == 0 {
		return nil, usagef("the vault password is empty")
	}
	return pw, nil
}

func (a *app) runExport(ctx context.Context, f exportFlags) error {
	if err := checkOutput(f.output); err != nil {
		return err
	}
	if err := checkOutDir(f.out); err != nil {
		return err
	}
	opts := ansible.ExportOptions{All: f.all, PinVersions: f.pin}
	if f.withSecrets {
		pw, err := a.vaultPassword(f.vaultFile)
		if err != nil {
			return err
		}
		defer clear(pw)
		opts.Vault = func(b []byte) (string, error) { return ansible.VaultEncrypt(pw, b) }
	}

	cwd, _ := os.Getwd()
	src0 := RecordSource{Inventories: f.inventories, Cwd: cwd, Limit: f.limit, VaultIDs: f.vaultIDs}
	if f.vaultFile != "" {
		// The password file that encrypts the secrets decrypts the
		// inventory too, as one project has one vault password.
		src0.VaultPasswordFiles = []string{f.vaultFile}
	}
	home, _ := os.UserHomeDir()
	readInventory := a.opts.ReadInventory
	if readInventory == nil {
		readInventory = ansible.RunInventory
	}
	inv, err := readInventory(ctx, src0.query(), cwd, home)
	if err != nil {
		return fmt.Errorf("read the inventory: %w", err)
	}
	// A fresh pass first, as a check takes one: the first boot and the
	// files' times it reads are never stored, and they choose what came
	// with the system image.
	var read map[string]RecordHostResult
	if !f.noRefresh && len(inv.Hosts) > 0 {
		names := make([]string, len(inv.Hosts))
		for i, h := range inv.Hosts {
			names[i] = h.Inventory
		}
		src := RecordSource{Inventories: f.inventories, Cwd: cwd, Limit: f.limit, VaultIDs: src0.VaultIDs, VaultPasswordFiles: src0.VaultPasswordFiles, LockWait: 450, RequireKnownKey: !f.acceptNewHostKey}
		if resp, err := a.recordPass(ctx, RecordRun{}, src, "", names, nil, false); err != nil {
			_, _ = fmt.Fprintf(a.opts.Stderr, "lemano ansible: the hosts could not be read first (%v): nothing is taken for part of the system image\n", err)
		} else {
			read = readByHost(resp.Hosts)
		}
	}
	rules, warning := explainRules()
	if warning != "" {
		_, _ = fmt.Fprintln(a.opts.Stderr, "lemano ansible: "+warning)
	}
	c, err := a.recordClient()
	if err != nil {
		return storeError(err)
	}
	defer func() { _ = c.Close() }()
	list, err := c.GetTargets(ctx, v1alpha1.GetTargetsRequest{})
	if err != nil {
		return storeError(err)
	}
	report := &ExportReport{Out: f.out}
	for _, s := range inv.Skipped {
		report.NotRead = append(report.NotRead, RecordHostResult{Host: s.Host, Reason: s.Reason})
	}
	mode := v1alpha1.ContentSafe
	if f.withSecrets {
		mode = v1alpha1.ContentAll
	}
	var hosts []ansible.ExportHost
	for _, h := range inv.Hosts {
		if r, ok := read[h.Inventory]; ok && r.ErrorReason != "" && exitcode.ForReason(r.ErrorReason) == exitcode.Identity {
			// A key not pinned, or changed: the host is not exported from
			// an older reading as if nothing were wrong.
			report.NotRead = append(report.NotRead, r)
			continue
		}
		m, _ := ansible.HostTargets([]string{h.Inventory}, list.Items)
		if len(m) != 1 {
			report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Inventory, Reason: "no target", Cause: "no target",
				Fix: "run lemano ansible discover first"})
			continue
		}
		target := m[0][1]
		objs, err := c.GetObjects(ctx, v1alpha1.ObjectsRequest{Name: target, IncludeStatus: true})
		if err != nil {
			report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Inventory, Target: target, Reason: errorText(err), ErrorReason: apiReason(err)})
			continue
		}
		gen := objs.Generation
		ex := explainFor(rules, read, h.Inventory)
		paths := ansible.ExportPaths(objs, ex, opts)
		contents := map[string]v1alpha1.FileContent{}
		if len(paths) > 0 {
			got, err := c.GetContents(ctx, v1alpha1.ContentsRequest{Name: target, Generation: &gen, Paths: paths, Content: mode})
			if err != nil {
				report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Inventory, Target: target, Reason: errorText(err), ErrorReason: apiReason(err)})
				continue
			}
			contents = got.Files
		}
		// The programs the written units start: known once the units are
		// read.
		if more := ansible.ExportExecPaths(objs, ex, opts, contents); len(more) > 0 {
			got, err := c.GetContents(ctx, v1alpha1.ContentsRequest{Name: target, Generation: &gen, Paths: more, Content: mode})
			if err != nil {
				report.NotRead = append(report.NotRead, RecordHostResult{Host: h.Inventory, Target: target, Reason: errorText(err), ErrorReason: apiReason(err)})
				continue
			}
			for p, fc := range got.Files {
				contents[p] = fc
			}
		}
		var facts *v1alpha1.Facts
		if t, err := c.GetTarget(ctx, v1alpha1.GetTargetRequest{Name: target}); err == nil && t != nil && t.Status != nil {
			facts = t.Status.Facts
		}
		hosts = append(hosts, ansible.ExportHost{Host: h.Inventory, Objects: objs, Contents: contents,
			Address: h.Address, Port: h.Port, User: h.User, Explain: ex, Facts: facts,
			Containers: read[h.Inventory].Containers, ContainersRead: read[h.Inventory].Recorded})
	}
	for _, n := range report.NotRead {
		msg := fmt.Sprintf("lemano ansible: %s not exported: %s", n.Host, n.Reason)
		if n.Fix != "" {
			msg += "; " + n.Fix
		}
		_, _ = fmt.Fprintln(a.opts.Stderr, msg)
	}
	if len(hosts) == 0 {
		return &exitError{code: ExitError, msg: "no host of the inventory can be exported"}
	}
	p, err := ansible.Export(hosts, opts)
	defer func() {
		if p != nil {
			for _, b := range p.Files {
				clear(b)
			}
		}
	}()
	if err != nil {
		return err
	}
	if err := writeProject(f.out, p.Files); err != nil {
		return err
	}
	report.Summary = p.Summary
	if f.output != outputTable {
		if err := printObject(a.opts.Stdout, f.output, report); err != nil {
			return err
		}
	} else {
		_, _ = io.WriteString(a.opts.Stdout, exportText(f.out, p.Summary))
	}
	if len(report.NotRead) > 0 {
		return &exitError{code: notReadCode(report.NotRead)}
	}
	return nil
}

// writeProject writes the project's files under dir.
func writeProject(dir string, files map[string][]byte) error {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // a project folder the user reads
			return fmt.Errorf("write the project: %w", err)
		}
		if err := os.WriteFile(p, files[n], 0o644); err != nil { //nolint:gosec // a project file the user reads
			return fmt.Errorf("write the project: %w", err)
		}
	}
	return nil
}

// exportText is the summary of an export, for people.
func exportText(out string, s ansible.ExportSummary) string {
	var b strings.Builder
	plural := func(n int, one, many string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", n, many)
	}
	fmt.Fprintf(&b, "lemano ansible: exported %s into %s\n", plural(len(s.Hosts), "host", "hosts"), out)
	fmt.Fprintf(&b, "  roles: %s\n", strings.Join(s.Roles, ", "))
	fmt.Fprintf(&b, "  shared: %s, %s; per host: %s (host_files/), %s (host_vars/)\n",
		plural(s.SharedFiles, "file", "files"), plural(s.SharedPackages, "package", "packages"),
		plural(s.HostFiles, "file", "files"), plural(s.HostValues, "value", "values"))
	local, copyByHand, other := 0, 0, 0
	for _, n := range s.NotExported {
		switch {
		case n.Why == ansible.NotExportedLocalPackage:
			local++
		case n.Copy:
			copyByHand++
		default:
			other++
		}
	}
	if local+copyByHand+other > 0 {
		var parts []string
		if local > 0 {
			parts = append(parts, plural(local, "package", "packages")+" installed from local files")
		}
		if copyByHand > 0 {
			parts = append(parts, plural(copyByHand, "file whose content is not kept", "files whose content is not kept"))
		}
		if other > 0 {
			parts = append(parts, plural(other, "other object", "other objects"))
		}
		fmt.Fprintf(&b, "  not exported: %s (see README.md)\n", strings.Join(parts, ", "))
	}
	if n := len(s.Secrets); n > 0 {
		if s.Vaulted {
			fmt.Fprintf(&b, "  secrets: %s encrypted with Ansible Vault (see README.md)\n", plural(n, "file", "files"))
		} else {
			fmt.Fprintf(&b, "  secrets: %s left as variables%s (see README.md, or rerun with --with-secrets for a faithful copy)\n", plural(n, "file", "files"), heldBack(s.Secrets))
		}
	}
	if s.Containers > 0 {
		fmt.Fprintf(&b, "  not moved: %s and the data of the applications (see README.md): back them up and restore them apart\n", plural(s.Containers, "container", "containers"))
	} else {
		fmt.Fprintf(&b, "  Lemano moves configuration, not application data\n")
	}
	vault := ""
	if s.Vaulted {
		vault = " --ask-vault-pass"
	}
	fmt.Fprintf(&b, "next: ansible-playbook -i %s %s --check%s\n",
		filepath.ToSlash(filepath.Join(out, "inventory.yml")), filepath.ToSlash(filepath.Join(out, "site.yml")), vault)
	return b.String()
}

// heldBack names the kinds of configuration among the secret files, from
// the roles they are in, so that a reader sees that more than keys is held
// back.
func heldBack(secrets []ansible.SecretVar) string {
	var fw, ssh bool
	for _, s := range secrets {
		fw = fw || s.Role == "firewall"
		ssh = ssh || s.Role == "ssh_server"
	}
	switch {
	case fw && ssh:
		return ", including firewall and SSH configuration"
	case fw:
		return ", including firewall configuration"
	case ssh:
		return ", including SSH configuration"
	}
	return ""
}

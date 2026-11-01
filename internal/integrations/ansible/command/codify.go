// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/integrations/ansible"
)

// EnvContentPaths names the file that lists the files whose content a
// diff shows: the callback plugin keeps what a template task would write
// to one of them, for the comparison.
const EnvContentPaths = "LEMANO_ANSIBLE_CONTENT_PATHS"

// EnvContentKey names the file that holds, in hex, the key of the keyed
// hashes the callback plugin makes of the inline content of copy tasks.
// The key is in a file only the user can read, never in the environment
// itself.
const EnvContentKey = "LEMANO_ANSIBLE_CONTENT_KEY"

// newContentKey makes a random key for one run and writes it, in hex,
// into dir, in a file only the user can read. It returns the key, which
// stays in memory, and the file's path.
func newContentKey(dir string) ([]byte, string, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, "", err
	}
	p := filepath.Join(dir, "content-key")
	if err := os.WriteFile(p, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		clear(key)
		return nil, "", err
	}
	return key, p, nil
}

// contentPathList lists the files of the hosts read whose content the
// content rules let a diff show: text files every user can read, that
// hold nothing other kinds keep sealed and that the target does not
// exclude.
func (a *app) contentPathList(ctx context.Context, hosts []string, read map[string]RecordHostResult) []string {
	if len(hosts) == 0 {
		return nil
	}
	c, err := a.recordClient()
	if err != nil {
		return nil
	}
	defer func() { _ = c.Close() }()
	var targets []string
	if read != nil {
		for _, r := range read {
			if r.Recorded && r.Target != "" {
				targets = append(targets, r.Target)
			}
		}
	} else if list, err := c.GetTargets(ctx, v1alpha1.GetTargetsRequest{}); err == nil {
		// Without a fresh pass, each host's latest generation.
		mapped, _ := ansible.HostTargets(hosts, list.Items)
		for _, m := range mapped {
			targets = append(targets, m[1])
		}
	}
	paths := []string{}
	for _, target := range targets {
		objs, err := c.GetObjects(ctx, v1alpha1.ObjectsRequest{Name: target, IncludeStatus: true})
		if err != nil {
			continue
		}
		var cands []string
		for _, it := range objs.Items {
			if it.Kind == "File" && contentShown(it.ID, it.Status) {
				cands = append(cands, it.ID)
			}
		}
		if len(cands) == 0 {
			continue
		}
		// The content rules have the last word: a file whose content
		// looks like it holds secrets is not listed. The content is read
		// in memory and dropped.
		gen := objs.Generation
		got, err := c.GetContents(ctx, v1alpha1.ContentsRequest{Name: target, Generation: &gen, Paths: cands, Content: v1alpha1.ContentSafe})
		if err != nil {
			continue
		}
		for _, p := range cands {
			if fc := got.Files[p]; fc.Data != nil {
				paths = append(paths, p)
			}
		}
		for _, fc := range got.Files {
			clear(fc.Data)
		}
	}
	return paths
}

// writeContentPaths writes, into dir, the list of contentPathList. It
// returns the file's path, or "" when there is none.
func (a *app) writeContentPaths(ctx context.Context, dir string, hosts []string, read map[string]RecordHostResult) string {
	paths := a.contentPathList(ctx, hosts, read)
	if paths == nil {
		return ""
	}
	b, err := json.Marshal(paths)
	if err != nil {
		return ""
	}
	p := filepath.Join(dir, "content-paths.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return ""
	}
	return p
}

// contentShown applies the content rules of a diff to a file's status.
func contentShown(path string, st map[string]any) bool {
	if st[files.TypeField] != "file" || st[files.BinaryField] == true || st[files.ContentExcludedField] == true {
		return false
	}
	mode, _ := st["mode"].(string)
	bits, err := strconv.ParseUint(mode, 8, 32)
	return err == nil && bits&0o004 != 0 && !files.HoldsSecrets(path) && files.SecretName(path) == ""
}

// codifyHosts gathers, for each compared host, its objects, its tasks'
// results and the content of its drifted and forgotten files under the
// content rules of a diff.
func (a *app) codifyHosts(ctx context.Context, report *CheckReport, req CheckRequest, withSecrets bool, contentKey []byte) ([]ansible.CodifyHost, error) {
	tasks := map[string][]ansible.TaskResult{}
	for _, h := range req.Hosts {
		tasks[h.Host] = h.Tasks
	}
	if len(report.Hosts) == 0 {
		return nil, nil
	}
	c, err := a.recordClient()
	if err != nil {
		return nil, storeError(err)
	}
	defer func() { _ = c.Close() }()
	out := make([]ansible.CodifyHost, 0, len(report.Hosts))
	for _, hc := range report.Hosts {
		ch := ansible.CodifyHost{Host: hc.Host, Check: hc, Tasks: tasks[hc.Host], ContentKey: contentKey, Contents: map[string]v1alpha1.FileContent{},
			Objects: &v1alpha1.ObjectList{Target: hc.Target}}
		if objs, err := c.GetObjects(ctx, v1alpha1.ObjectsRequest{Name: hc.Target, IncludeStatus: true}); err == nil {
			ch.Objects = objs
		}
		var paths []string
		forgotten := map[string]bool{}
		for _, o := range hc.Objects {
			if p, ok := strings.CutPrefix(o.ID, "File/"); ok && (o.State == ansible.StateDrifted || o.State == ansible.StateForgotten) {
				paths = append(paths, p)
			}
			if o.State == ansible.StateForgotten {
				forgotten[o.ID] = true
			}
		}
		// The files the tasks of forgotten objects write.
		paths = append(paths, ansible.ExportPaths(ch.Objects, ansible.Explain{}, ansible.ExportOptions{Only: forgotten})...)
		if len(paths) > 0 {
			gen := hc.Generation
			got, err := c.GetContents(ctx, v1alpha1.ContentsRequest{Name: hc.Target, Generation: &gen, Paths: paths, Content: v1alpha1.ContentSafe})
			if err == nil {
				ch.Contents = got.Files
			}
			var hidden []string
			for p, fc := range ch.Contents {
				if fc.Data == nil && v1alpha1.ContentHidden(fc.Reason) {
					hidden = append(hidden, p)
				}
			}
			if len(hidden) > 0 {
				// Read in memory, to tell whether a hidden file's content
				// changed: it is never shown, and written only with
				// --with-secrets, encrypted.
				sort.Strings(hidden)
				if got, err := c.GetContents(ctx, v1alpha1.ContentsRequest{Name: hc.Target, Generation: &gen, Paths: hidden, Content: v1alpha1.ContentAll}); err == nil {
					ch.Hidden = got.Files
					if withSecrets {
						ch.Secrets = got.Files
					}
				}
			}
		}
		out = append(out, ch)
	}
	return out, nil
}

func absPaths(ps []string, cwd string) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		out[i] = filepath.Clean(p)
	}
	return out
}

// codifyArgs is a command line of lemano ansible codify.
type codifyArgs struct {
	check              checkArgs
	only, skip         []string
	out                string
	write, autoApprove bool
	withSecrets        bool
}

func splitCodifyArgs(args []string) (codifyArgs, error) {
	var c codifyArgs
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, v, has := strings.Cut(a, "=")
		value := func() (string, error) {
			if has {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", usagef("%s needs a value", name)
			}
			i++
			return args[i], nil
		}
		var err error
		switch name {
		case "--only", "--skip", "--out":
			var x string
			if x, err = value(); err != nil {
				return c, err
			}
			switch name {
			case "--only":
				c.only = append(c.only, x)
			case "--skip":
				c.skip = append(c.skip, x)
			default:
				c.out = x
			}
		case "--write":
			c.write = true
		case "--with-secrets":
			c.withSecrets = true
		case "--auto-approve":
			c.autoApprove = true
		case "-o", "--output", "--detailed-exitcode":
			return c, usagef("codify does not take %s", name)
		default:
			rest = append(rest, a)
		}
	}
	ca, err := splitCheckArgs(rest)
	if err != nil {
		return c, err
	}
	c.check = ca
	c.check.withSecrets = c.withSecrets
	if c.out != "" && c.write {
		return c, usagef("give --out or --write, not both")
	}
	return c, nil
}

func (a *app) codifyCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "codify PLAYBOOK... [-i INVENTORY]... [--limit PATTERN] [flags] [ansible-playbook flags]",
		Short: "Propose the edits that make your roles describe your servers",
		Example: `  lemano ansible codify site.yml -i inventories/prod/hosts.yml
  lemano ansible codify site.yml -i hosts.ini --out codify.patch
  lemano ansible codify site.yml -i hosts.ini --only htop --write`,
		Long: `Run the check of lemano ansible check, then propose, for each object that
is drifted, missing or forgotten, the edit of your roles that would keep
the server as it is: a value changed where it is defined (in the task, or
in the vars file that defines the variable), a task or list item removed,
a task added to the role that manages the same thing. Each finding is
shown with its content diff, who changed it and when, and where its edit
goes. The edits change only the text they must: comments, quoting and
indentation stay as you wrote them, and each edited file is parsed again
to check that nothing else changed.

Nothing is written without --out or --write. --out writes the edits as a
patch to review and apply with git apply or patch -p1; --write edits the
files in place after one approval. Roles installed outside the project
(from Galaxy or a collection) are never edited. Lemano runs no version
control command: what you do with the edits is yours.

Flags:
  -i, --inventory INVENTORY  an inventory, as ansible-playbook takes it (repeatable)
      --limit PATTERN        the hosts to check, as ansible-playbook --limit takes it
      --only NAME            codify this object only (Kind/identity or identity; repeatable)
      --skip NAME            leave this object out (repeatable)
      --out FILE             write the edits as a patch to FILE (which must not exist)
      --write                edit the files in place, after one approval
      --auto-approve         with --write, do not ask
      --with-secrets         write the content of files Lemano does not show as
                             Ansible Vault values (password from --vault-password-file,
                             else asked without echo)
      --allow-unsafe-tasks   run the playbook even when tasks run for real in check mode
      --no-refresh           compare with each host's latest generation, without a new pass
      --accept-new-host-key  pin the key of a host that has none pinned and is not in your
                             known_hosts files (without it, such a host is refused)

Every other flag goes to ansible-playbook (-e, --vault-password-file,
-u and the like).

Exit codes: 0 done; 2 unsafe tasks refused, a usage error, or the edits
not approved; 7 a host could not be read or compared; 1 other errors.`,
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, h := range args {
				if h == "-h" || h == "--help" {
					return cmd.Help()
				}
			}
			return a.runCodify(cmd.Context(), args)
		},
	}
}

func (a *app) runCodify(ctx context.Context, args []string) error {
	ca, err := splitCodifyArgs(args)
	if err != nil {
		return err
	}
	if ca.out != "" {
		if _, err := os.Lstat(ca.out); err == nil {
			return usagef("%s already exists: give a new file to --out", ca.out)
		}
	}
	if ca.write && !ca.autoApprove && !a.stdinIsTerminal() {
		// Before any work: the approval is asked on a terminal, and
		// reading it from a pipe could wait for ever.
		return usagef("--write asks for approval and there is no terminal to ask on: give --auto-approve, or --out FILE to write a patch to review")
	}
	var vault func([]byte) (string, error)
	if ca.withSecrets {
		// The password that decrypts the project's Vault values encrypts
		// the new ones.
		pw, err := a.vaultPassword(vaultFileOf(ca.check.extra))
		if err != nil {
			return err
		}
		defer clear(pw)
		vault = func(b []byte) (string, error) { return ansible.VaultEncrypt(pw, b) }
	}
	run, err := a.checkPlaybook(ctx, ca.check)
	if err != nil {
		return err
	}
	playbooks := absPaths(ca.check.playbooks, run.cwd)
	opts := ansible.CodifyOptions{Root: filepath.Dir(playbooks[0]), Playbooks: playbooks, Only: ca.only, Skip: ca.skip, Vault: vault,
		Plays: run.plays}
	plan, err := ansible.Codify(run.hosts, opts)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprint(a.opts.Stdout, ansible.CodifyText(plan, run.hosts, ca.check.playbooks))
	for _, s := range notReadText(run.report.NotRead) {
		_, _ = fmt.Fprintln(a.opts.Stdout, s)
	}
	putBack := putBackCommand(ca.check) + a.revertHints(ctx, run.report)
	partial := func() error {
		if len(run.report.NotRead) > 0 {
			return &exitError{code: notReadCode(run.report.NotRead)}
		}
		return nil
	}
	if len(plan.Files) == 0 {
		_, _ = fmt.Fprint(a.opts.Stdout, ansible.CodifyEnd(plan, "nothing to edit", putBack))
		return partial()
	}
	if err := a.syntaxCheck(ctx, opts.Root, plan, ca.check); err != nil {
		return err
	}
	switch {
	case ca.out != "":
		f, err := os.OpenFile(ca.out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // the operator's own file
		if err != nil {
			return err
		}
		_, werr := f.WriteString(ansible.Patch(plan))
		if err := errors.Join(werr, f.Close()); err != nil {
			return err
		}
		_, _ = fmt.Fprint(a.opts.Stdout, ansible.CodifyEnd(plan,
			"wrote "+ca.out+"; review it, then apply it with git apply or patch -p1", putBack))
	case ca.write:
		if !ca.autoApprove {
			_, _ = fmt.Fprintf(a.opts.Stdout, "\nedit %d files in place? Only 'yes' will be accepted: ", len(plan.Files))
			line, _ := bufio.NewReader(a.opts.Stdin).ReadString('\n')
			if strings.TrimSpace(line) != "yes" {
				return &exitError{code: 2, msg: "not approved: nothing was written"}
			}
		}
		if err := writeEdits(opts.Root, plan); err != nil {
			return err
		}
		_, _ = fmt.Fprint(a.opts.Stdout, ansible.CodifyEnd(plan, "edited the files in place", putBack))
	default:
		_, _ = fmt.Fprint(a.opts.Stdout, ansible.CodifyEnd(plan, "", putBack))
		_, _ = fmt.Fprintln(a.opts.Stdout, "nothing written: add --out FILE to write a patch, or --write to edit the files")
	}
	return partial()
}

// revertHints offers, for each host whose history has a recorded Ansible
// run that wrote a generation, the revert to the newest such generation.
func (a *app) revertHints(ctx context.Context, report *CheckReport) string {
	c, err := a.recordClient()
	if err != nil {
		return ""
	}
	defer func() { _ = c.Close() }()
	var parts []string
	for _, h := range report.Hosts {
		if h.Target == "" {
			continue
		}
		hist, err := c.History(ctx, v1alpha1.HistoryRequest{Name: h.Target})
		if err != nil {
			continue
		}
		if seq, ok := lastRunGeneration(hist.Runs); ok {
			parts = append(parts, fmt.Sprintf("lemano revert %s --to %d", h.Target, seq))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "; or back to the generation after the last Ansible run: " + strings.Join(parts, "; ")
}

// lastRunGeneration returns the generation the newest recorded Ansible
// run wrote.
func lastRunGeneration(runs []v1alpha1.RunPass) (int64, bool) {
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Tool == ansible.RecordTool && runs[i].Generation != nil {
			return *runs[i].Generation, true
		}
	}
	return 0, false
}

// vaultFileOf returns the --vault-password-file the command line gives
// ansible-playbook, if any.
func vaultFileOf(extra []string) string {
	for i, a := range extra {
		name, v, has := strings.Cut(a, "=")
		if name != "--vault-password-file" && name != "--vault-pass-file" {
			continue
		}
		if has {
			return v
		}
		if i+1 < len(extra) {
			return extra[i+1]
		}
	}
	return ""
}

// putBackCommand is the user's own command that puts the servers back to
// what the roles say.
func putBackCommand(ca checkArgs) string {
	parts := []string{ansible.PlaybookCommand}
	for _, i := range ca.inventories {
		parts = append(parts, "-i", i)
	}
	parts = append(parts, ca.playbooks...)
	if ca.limit != "" {
		parts = append(parts, "--limit", ca.limit)
	}
	return strings.Join(parts, " ")
}

// writeEdits writes each edited file, through a new file renamed over
// the old one, keeping its mode.
func writeEdits(root string, plan *ansible.CodifyPlan) error {
	for _, rel := range plan.Edited() {
		p := filepath.Join(root, filepath.FromSlash(rel))
		mode := fs.FileMode(0o644)
		if st, err := os.Stat(p); err == nil {
			mode = st.Mode().Perm()
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // a folder of the user's project
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(p), ".lemano-codify-*")
		if err != nil {
			return err
		}
		_, werr := tmp.Write(plan.Files[rel].New)
		if err := errors.Join(werr, tmp.Chmod(mode), tmp.Close()); err != nil {
			_ = os.Remove(tmp.Name())
			return err
		}
		if err := os.Rename(tmp.Name(), p); err != nil {
			_ = os.Remove(tmp.Name())
			return err
		}
	}
	return nil
}

// syntaxCheck applies the edits to a copy of the project and runs
// ansible-playbook --syntax-check on it: edits that break the project are
// never written.
func (a *app) syntaxCheck(ctx context.Context, root string, plan *ansible.CodifyPlan, ca checkArgs) error {
	if a.opts.RunPlaybook != nil {
		return nil // tests run no Ansible
	}
	path, err := exec.LookPath(ansible.PlaybookCommand)
	if err != nil {
		return nil
	}
	dir, err := os.MkdirTemp("", "lemano-ansible-codify-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := copyProject(root, dir); err != nil {
		return fmt.Errorf("copy the project for its syntax check: %w", err)
	}
	if err := writeEdits(dir, plan); err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	args := []string{"--syntax-check"}
	for _, i := range ca.inventories {
		args = append(args, "-i", absPaths([]string{i}, cwd)[0])
	}
	for _, p := range absPaths(ca.playbooks, cwd) {
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		args = append(args, filepath.Join(dir, rel))
	}
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // ansible-playbook on a copy of the user's project
	cmd.Dir = dir
	cmd.Env = os.Environ()
	if cfg := filepath.Join(dir, "ansible.cfg"); fileExists(cfg) {
		cmd.Env = append(cmd.Env, "ANSIBLE_CONFIG="+cfg)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("the edited project fails ansible-playbook --syntax-check, so nothing was written:\n%s", out)
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// copyProject copies the project's files, leaving out version control
// folders, which Lemano never reads.
func copyProject(root, dst string) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir() && (d.Name() == ".git" || d.Name() == ".hg" || d.Name() == ".svn"):
			return filepath.SkipDir
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case d.Type()&fs.ModeSymlink != 0:
			l, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(l, target) //nolint:gosec // target is under this command's own new temporary folder
		case !d.Type().IsRegular():
			return nil
		}
		b, err := os.ReadFile(p) //nolint:gosec // a file of the user's own project
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o600) //nolint:gosec // target is under this command's own new temporary folder
	})
}

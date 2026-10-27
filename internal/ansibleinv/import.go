// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/opafra/lemano/internal/targets"
)

// ImportOptions say what to import and where to write it.
type ImportOptions struct {
	// Query is what ansible-inventory is asked; ignored with FromJSON.
	Query Query
	// FromJSON is a file holding the output of ansible-inventory --list;
	// when set, nothing is run.
	FromJSON string
	// Out is the generated file. Empty means a preview: the file's content
	// is in the report and nothing is read or written on disk.
	Out string
	// Prune drops from Out the hosts that are gone from the inventory.
	Prune bool
	// Options say how paths in the inventory are read.
	Options
	// Now is the date written in the file's header.
	Now time.Time
}

// Report is what an import did.
type Report struct {
	// Out is the generated file; empty for a preview.
	Out string `json:"out"`
	// Source says where the inventory came from.
	Source string `json:"source"`
	// Written is set when Out was written; it is not when nothing in it
	// would change, nor for a preview.
	Written bool `json:"written"`
	// Content is the generated file, for a preview.
	Content string `json:"content,omitempty"`
	// Hosts is the number of hosts in the inventory.
	Hosts int `json:"hosts"`
	// Added, Updated and Unchanged name the hosts imported.
	Added     []string `json:"added"`
	Updated   []string `json:"updated"`
	Unchanged []string `json:"unchanged"`
	// Removed names the hosts the file held that the inventory no longer
	// has; Pruned says whether they were dropped from the file. Retained
	// names those the inventory still has but this import could not
	// import: the file keeps its earlier target for them, pruned or not.
	Removed  []string `json:"removed"`
	Pruned   bool     `json:"pruned"`
	Retained []string `json:"retained"`
	// Renamed lists the hosts whose target name differs from their
	// inventory name.
	Renamed []Rename `json:"renamed"`
	// Skipped, Warnings and BadGroups are what Convert reported.
	Skipped   []Skip     `json:"skipped"`
	Warnings  []Warning  `json:"warnings"`
	BadGroups []BadGroup `json:"badGroups"`
	// Referenced are the password variables that became references in the
	// targets: information, the password is asked of Ansible at each use.
	Referenced []Warning `json:"referenced"`
	// Unchecked are target files that could not be read to check their
	// names against the import's, with what is wrong with each.
	Unchecked []string `json:"unchecked"`
}

// Conflict is a target name the import would write that another target
// file declares.
type Conflict struct {
	Name string
	File string
	Line int
}

// ConflictError is the error of an import whose targets share a name with
// targets of other files. Nothing was written.
type ConflictError struct {
	Out       string
	Conflicts []Conflict
}

func (e *ConflictError) Error() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d target name(s) are already declared in other files, so nothing was written to %s:", len(e.Conflicts), e.Out)
	for _, c := range e.Conflicts {
		fmt.Fprintf(&sb, "\n  %s: %s:%d", c.Name, c.File, c.Line)
	}
	sb.WriteString("\nRemove them from those files, or import to another directory with --out")
	return sb.String()
}

// Errors of an import.
var (
	// ErrNoHosts is the error of an inventory with no host: Ansible prints
	// an empty inventory, without failing, for a path it cannot read, and
	// importing that would report every host as removed.
	ErrNoHosts = errors.New("the inventory has no host: check the -i path, or run ansible-inventory --list yourself to see what Ansible makes of it")
	// ErrNothingImportable is the error of an inventory none of whose hosts
	// can be a target.
	ErrNothingImportable = errors.New("no host could be imported")
	// ErrTooLarge is the error of an import that would write a file the
	// loader refuses.
	ErrTooLarge = errors.New("too many hosts for one target file")
)

// Import reads an inventory and writes its hosts as targets to o.Out.
//
// The file is rewritten only when it is a generated one, or does not exist;
// anything else at that path is [ErrNotGenerated] and untouched. The names
// are checked against the target files under the file's directory first:
// a name that another file declares is a [ConflictError] and nothing is
// written. Nothing is written either when the file would not change.
func Import(ctx context.Context, o ImportOptions) (*Report, error) {
	var (
		out      string
		existing []byte
		mode     fs.FileMode
		err      error
	)
	preview := o.Out == ""
	if !preview {
		if out, err = filepath.Abs(o.Out); err != nil {
			return nil, fmt.Errorf("resolve %s: %w", o.Out, err)
		}
		if existing, mode, err = readGenerated(out); err != nil {
			return nil, err
		}
	}

	inv, source, err := readInventory(ctx, o)
	if err != nil {
		return nil, err
	}
	if len(inv.Hosts) == 0 {
		return nil, ErrNoHosts
	}
	// A saved output cannot be asked again: only a live inventory gives
	// password references.
	o.References = o.FromJSON == ""
	o.Inventories = referenceSources(o.Query.Inventories, o.Cwd, out)
	if o.References && setsPasswords(inv) {
		// The references name the configuration file in effect, so that
		// Ansible finds it, and the relative paths in it, wherever lemano
		// runs later. If Ansible cannot say, they name none.
		if cfg, err := ConfigFile(ctx); err == nil && cfg != "" {
			var dir string
			if out != "" {
				dir = filepath.Dir(out)
			}
			o.Config = referenceSource(cfg, o.Cwd, dir)
		}
	}
	res, err := Convert(inv, o.Options)
	if err != nil {
		return nil, err
	}
	if len(res.Hosts) == 0 && existing == nil {
		return nil, fmt.Errorf("%w, all were skipped:%s", ErrNothingImportable, skipSummary(res.Skipped))
	}

	rep := &Report{
		Out: o.Out, Source: source, Hosts: len(inv.Hosts), Pruned: o.Prune,
		Renamed: res.Renames, Skipped: res.Skipped, Warnings: res.Warnings, BadGroups: res.BadGroups,
		Referenced: res.Referenced,
	}
	if !preview {
		conflicts, unchecked, err := findConflicts(ctx, out, res.Hosts)
		if err != nil {
			return nil, err
		}
		rep.Unchecked = unchecked
		if len(conflicts) > 0 {
			return nil, &ConflictError{Out: o.Out, Conflicts: conflicts}
		}
	}

	// A host that is still in the inventory and cannot be imported keeps
	// the target an earlier import wrote for it: only a host that is gone
	// is dropped.
	retain := make(map[string]bool, len(res.Skipped))
	for _, s := range res.Skipped {
		retain[s.Name] = true
	}
	merged, err := Merge(existing, res.Hosts, source, o.Now, o.Prune, retain)
	if err != nil {
		return nil, err
	}
	rep.Added, rep.Updated, rep.Unchanged = merged.Added, merged.Updated, merged.Unchanged
	rep.Removed, rep.Retained = merged.Removed, merged.Retained
	for _, s := range res.Skipped {
		if slices.Contains(merged.Retained, s.Name) {
			rep.Warnings = append(rep.Warnings, Warning{Host: s.Host, Variable: "target " + s.Name,
				Message: "is still in the inventory and could not be imported: the file keeps its earlier target"})
		}
	}
	if err := checkSize(merged.Content); err != nil {
		return nil, err
	}
	switch {
	case preview:
		rep.Content = string(merged.Content)
	case merged.Changed:
		if err := writeAtomic(out, merged.Content, mode); err != nil {
			return nil, err
		}
		rep.Written = true
	}
	// Lists are never null in JSON.
	for _, l := range []*[]string{&rep.Added, &rep.Updated, &rep.Unchanged, &rep.Removed, &rep.Retained, &rep.Unchecked} {
		if *l == nil {
			*l = []string{}
		}
	}
	if rep.Renamed == nil {
		rep.Renamed = []Rename{}
	}
	if rep.Skipped == nil {
		rep.Skipped = []Skip{}
	}
	if rep.Warnings == nil {
		rep.Warnings = []Warning{}
	}
	if rep.BadGroups == nil {
		rep.BadGroups = []BadGroup{}
	}
	if rep.Referenced == nil {
		rep.Referenced = []Warning{}
	}
	return rep, nil
}

// setsPasswords reports whether any host of the inventory sets a login or a
// sudo password variable to something.
func setsPasswords(inv *Inventory) bool {
	for _, vars := range inv.Hosts {
		for _, names := range [][]string{loginPasswordVars, sudoPasswordVars} {
			for _, n := range names {
				if v, ok := vars[n]; ok && !emptyValue(v) {
					return true
				}
			}
		}
	}
	return false
}

// referenceSources writes the inventories as the password references of the
// generated file name them: a path relative to the file's directory (the
// directory of out), or absolute for a preview. A host list, a ~ path and
// a source relative to an unknown directory stay as they were given.
func referenceSources(inventories []string, cwd, out string) []string {
	var dir string
	if out != "" {
		dir = filepath.Dir(out)
	}
	var sources []string
	for _, inv := range inventories {
		sources = append(sources, referenceSource(inv, cwd, dir))
	}
	return sources
}

func referenceSource(inv, cwd, dir string) string {
	if strings.Contains(inv, ",") || strings.HasPrefix(inv, "~") {
		return inv
	}
	p := inv
	if !filepath.IsAbs(p) && cwd != "" {
		p = filepath.Join(cwd, p)
	}
	if !filepath.IsAbs(p) {
		return inv
	}
	p = filepath.Clean(p)
	if dir != "" {
		if rel, err := filepath.Rel(dir, p); err == nil && !strings.HasPrefix(rel, "~") && !strings.Contains(rel, ",") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(p)
}

// maxSkipsShown is how many skipped hosts an error lists.
const maxSkipsShown = 10

// skipSummary lists why hosts were skipped, for the error of an import in
// which none could be imported, since there is no report to show them.
func skipSummary(skips []Skip) string {
	var sb strings.Builder
	for i, s := range skips {
		if i == maxSkipsShown {
			fmt.Fprintf(&sb, "\n  and %d more", len(skips)-i)
			break
		}
		fmt.Fprintf(&sb, "\n  %s: %s", s.Host, s.Reason)
	}
	return sb.String()
}

// readInventory runs ansible-inventory or reads the saved output.
func readInventory(ctx context.Context, o ImportOptions) (*Inventory, string, error) {
	if o.FromJSON == "" {
		inv, err := Run(ctx, o.Query)
		return inv, "ansible-inventory " + strings.Join(o.Query.Args(), " "), err
	}
	f, err := os.Open(o.FromJSON)
	if err != nil {
		return nil, "", fmt.Errorf("open %s: %w", o.FromJSON, errors.Unwrap(err))
	}
	defer func() { _ = f.Close() }() // read-only: a close error cannot lose data
	inv, err := Parse(f)
	if err != nil {
		return nil, "", fmt.Errorf("%s: %w", o.FromJSON, err)
	}
	return inv, "ansible-inventory output saved in " + filepath.Base(o.FromJSON), nil
}

// readGenerated reads the file at path if there is one. A file that is not
// a generated one is [ErrNotGenerated]; no file gives nil.
func readGenerated(path string) (data []byte, mode fs.FileMode, err error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o600, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("check %s: %w", path, errors.Unwrap(err))
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.Open(path) //nolint:gosec // G304: the operator's chosen output file
	if err != nil {
		return nil, 0, fmt.Errorf("open %s: %w", path, errors.Unwrap(err))
	}
	defer func() { _ = f.Close() }() // read-only: a close error cannot lose data
	data, err = io.ReadAll(io.LimitReader(f, targets.MaxFileSize+1))
	if err != nil {
		return nil, 0, fmt.Errorf("read %s: %w", path, err)
	}
	if !targets.IsGenerated(data) {
		return nil, 0, fmt.Errorf("%w: %s; choose another file with --out", ErrNotGenerated, path)
	}
	return data, info.Mode().Perm(), nil
}

func checkSize(content []byte) error {
	if len(content) > targets.MaxFileSize {
		return fmt.Errorf("%w: the file would be larger than %d bytes, which the loader refuses; narrow the import with --limit", ErrTooLarge, targets.MaxFileSize)
	}
	if n := strings.Count(string(content), "\n"+docSeparator+"\n"); n > targets.MaxDocuments {
		return fmt.Errorf("%w: more than %d hosts, which the loader refuses; narrow the import with --limit", ErrTooLarge, targets.MaxDocuments)
	}
	return nil
}

// findConflicts looks for the names of hosts among the targets of the other
// files under out's directory, the tree discover reads. A file that does
// not load cannot be checked: it is returned in unchecked, with the first
// thing wrong in it, and discover will refuse it too.
func findConflicts(ctx context.Context, out string, hosts []Host) (conflicts []Conflict, unchecked []string, err error) {
	names := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		names[h.Name] = true
	}
	outInfo, _ := os.Stat(out)

	dir := filepath.Dir(out)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil // nothing there to conflict with: the import creates it
	}
	files, walkErr := targets.Files(ctx, dir)
	if walkErr != nil {
		var es targets.Errors
		if !errors.As(walkErr, &es) {
			return nil, nil, walkErr
		}
		for _, e := range es {
			unchecked = append(unchecked, e.Error())
		}
	}
	for _, file := range files {
		if info, statErr := os.Stat(file); statErr == nil && outInfo != nil && os.SameFile(info, outInfo) {
			continue
		}
		found, loadErr := targets.Load(ctx, file)
		if loadErr != nil {
			var es targets.Errors
			if !errors.As(loadErr, &es) {
				return nil, nil, loadErr
			}
			unchecked = append(unchecked, es[0].Error())
			continue
		}
		for _, t := range found {
			if names[t.Name] {
				conflicts = append(conflicts, Conflict{Name: t.Name, File: t.File, Line: t.Line})
			}
		}
	}
	slices.SortFunc(conflicts, func(a, b Conflict) int { return strings.Compare(a.Name, b.Name) })
	return conflicts, unchecked, nil
}

// writeAtomic replaces path with data through a temporary file in the same
// directory, so that a reader never sees half a file and a failure leaves
// the old one.
func writeAtomic(path string, data []byte, mode fs.FileMode) (err error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", dir, errors.Unwrap(err))
	}
	tmp, err := os.CreateTemp(dir, ".lemano-import-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, errors.Unwrap(err))
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, errors.Unwrap(err))
	}
	return nil
}

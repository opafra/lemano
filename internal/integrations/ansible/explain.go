// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

// ExplainRule says that the scripts of a package write files no package
// owns: on a host where the package is installed, a file that matches
// one of the globs is explained by it, counted and not listed.
type ExplainRule struct {
	Package string   `yaml:"package"`
	Files   []string `yaml:"files"`
}

type explainFile struct {
	Format int           `yaml:"format"`
	Rules  []ExplainRule `yaml:"rules"`
}

//go:embed explain/*.yaml
var explainFS embed.FS

// ParseExplainRules reads a file of rules: format 1, each rule a package
// name and absolute globs, as path.Match reads them.
func ParseExplainRules(b []byte) ([]ExplainRule, error) {
	var f explainFile
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("not a file of rules: %w", err)
	}
	if f.Format != 1 {
		return nil, fmt.Errorf("format %d is not read: format 1 is", f.Format)
	}
	for i, r := range f.Rules {
		if r.Package == "" || strings.ContainsAny(r.Package, " /*?[") {
			return nil, fmt.Errorf("rule %d: package must be a package name", i+1)
		}
		if len(r.Files) == 0 {
			return nil, fmt.Errorf("rule %d (%s): no files", i+1, r.Package)
		}
		for _, g := range r.Files {
			if !strings.HasPrefix(g, "/") {
				return nil, fmt.Errorf("rule %d (%s): %q is not an absolute path", i+1, r.Package, g)
			}
			if _, err := path.Match(g, ""); err != nil {
				return nil, fmt.Errorf("rule %d (%s): %q: %w", i+1, r.Package, g, err)
			}
		}
	}
	return f.Rules, nil
}

// BuiltinExplainRules returns the rules shipped with Lemano.
func BuiltinExplainRules() ([]ExplainRule, error) {
	names, err := explainFS.ReadDir("explain")
	if err != nil {
		return nil, err
	}
	var out []ExplainRule
	for _, n := range names {
		b, err := explainFS.ReadFile("explain/" + n.Name())
		if err != nil {
			return nil, err
		}
		rules, err := ParseExplainRules(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n.Name(), err)
		}
		out = append(out, rules...)
	}
	return out, nil
}

// LoadExplainRules reads the *.yaml files of dir, in name order; a
// folder that does not exist holds no rules.
func LoadExplainRules(dir string) ([]ExplainRule, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []ExplainRule
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // the user's own folder of rules
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		rules, err := ParseExplainRules(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		out = append(out, rules...)
	}
	return out, nil
}

// Explain is what explains objects beyond their kind: the rules of
// package scripts, and what a fresh pass read for this comparison.
type Explain struct {
	Rules []ExplainRule
	// Image asks for the system-image rule. It needs a fresh pass: with
	// Image and no TimesRead, the objects it would explain stay listed
	// and say they could not be explained.
	Image bool
	// TimesRead is set when a fresh pass read the host for this
	// comparison. FirstBoot is then the time of the host's first boot (0
	// when nothing marks it), ImageFiles the files no package owns that
	// the pass found made and last changed before it, and BirthTimes says
	// whether the file system gave birth times at all. These come from
	// times that a rewrite of a file moves: they are volatile, never
	// stored, and without a fresh pass nothing is taken for part of the
	// image.
	TimesRead  bool
	FirstBoot  int64
	ImageFiles map[string]bool
	BirthTimes bool
	// DistroSources are the package source files that are the
	// distribution's own (see DistroSources): they are not forgotten.
	DistroSources map[string]bool
}

// explainer is an Explain applied to one generation.
type explainer struct {
	Explain
	installed map[string]bool
	// dirOwners holds, per folder, the packages that own files in it;
	// several is "" in the map.
	dirOwners map[string]string
	// mounts maps the host path of each container bind mount to the
	// container that uses it (and its compose project).
	mounts map[string]string
}

// mountOf returns the container whose bind mount holds p, the one with
// the longest source when several do, or "".
func (e *explainer) mountOf(p string) string {
	best, who := "", ""
	for src, c := range e.mounts {
		if (p == src || strings.HasPrefix(p, strings.TrimSuffix(src, "/")+"/")) && len(src) > len(best) {
			best, who = src, c
		}
	}
	return who
}

func newExplainer(ex Explain, items []v1alpha1.ObjectItem) *explainer {
	e := &explainer{Explain: ex, installed: map[string]bool{}, dirOwners: map[string]string{}, mounts: map[string]string{}}
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case "ContainerMount":
			src, c := statusString(it, "source"), statusString(it, "container")
			if src == "" || c == "" || src == "/" {
				continue
			}
			if p := statusString(it, "project"); p != "" {
				c += " (compose project " + p + ")"
			}
			e.mounts[path.Clean(src)] = c
		case "Package":
			name := it.ID
			if j := strings.IndexByte(name, ':'); j > 0 {
				name = name[:j]
			}
			e.installed[name] = true
		case "File":
			if statusString(it, "ownership") != "package" {
				continue
			}
			d, owner := path.Dir(it.ID), statusString(it, "packageOwner")
			prev, seen := e.dirOwners[d]
			switch {
			case strings.Contains(owner, ", ") || seen && prev != owner:
				e.dirOwners[d] = ""
			case !seen:
				e.dirOwners[d] = owner
			}
		}
	}
	return e
}

// scriptOf returns the installed package whose scripts make the file p.
func (e *explainer) scriptOf(p string) string {
	for _, r := range e.Rules {
		if !e.installed[r.Package] {
			continue
		}
		for _, g := range r.Files {
			if ok, _ := path.Match(g, p); ok {
				return r.Package
			}
		}
	}
	return ""
}

// addedTo returns the one package that owns the other files of p's
// folder, or "".
func (e *explainer) addedTo(p string) string {
	return e.dirOwners[path.Dir(p)]
}

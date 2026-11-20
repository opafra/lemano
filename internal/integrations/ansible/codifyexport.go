// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

// exportForgotten writes the forgotten objects of the kinds codify does
// not write itself (services, accounts, keys, sudo rules, cron entries,
// kernel settings, mounts, firewall rules) with the export's tasks: the
// export of these objects alone is made, its lists of values are written
// into its tasks where every host shares them, and its tasks go to the
// role of the project that already manages the same kind of thing, else
// to a new role named as the export names it.
func (c *codifier) exportForgotten(plan *CodifyPlan, items []forgottenItem, byFile map[string][]Claim, fileNames []string) {
	if len(items) == 0 {
		return
	}
	only := map[string]bool{}
	findingOf := map[string]int{}
	for _, it := range items {
		id := it.kind + "/" + it.id
		only[id] = true
		findingOf[id] = it.finding
	}
	var ehs []ExportHost
	for _, h := range c.hosts {
		contents := h.Contents
		if c.opts.Vault != nil && len(h.Secrets) > 0 {
			// The export writes a secret file's content only encrypted.
			contents = map[string]v1alpha1.FileContent{}
			for k, v := range h.Secrets {
				contents[k] = v
			}
			for k, v := range h.Contents {
				if v.Data != nil {
					contents[k] = v
				}
			}
		}
		ehs = append(ehs, ExportHost{Host: h.Host, Objects: h.Objects, Contents: contents})
	}
	p, err := Export(ehs, ExportOptions{Only: only, Vault: c.opts.Vault})
	notPatched := func(id, why string) {
		if i, ok := findingOf[id]; ok && plan.Findings[i].NotPatched == "" {
			plan.Findings[i].NotPatched = why
		}
	}
	if err != nil {
		for id := range only {
			notPatched(id, "the export of the object failed: "+err.Error())
		}
		return
	}
	for _, ne := range p.Summary.NotExported {
		notPatched(ne.ID, ne.Why)
	}
	// Which export role holds each object.
	roleOf := map[string]string{}
	for hi, h := range c.hosts {
		byID := map[string]*v1alpha1.ObjectItem{}
		for i := range h.Objects.Items {
			it := &h.Objects.Items[i]
			byID[it.Kind+"/"+it.ID] = it
		}
		for _, t := range p.Tasks[c.hosts[hi].Host] {
			claims, _ := Claims(t)
			for _, cl := range claims {
				for _, id := range matchClaim(cl, h.Objects.Items, byID) {
					if only[id] && roleOf[id] == "" {
						roleOf[id] = t.Role
					}
				}
			}
		}
	}
	ufwCovered := c.ufwCovered(p.Exported)
	// A task of the project that enables ufw is enough: no second one.
	for _, claims := range byFile {
		for _, cl := range claims {
			c.ufwEnabled = c.ufwEnabled || cl.ID == ufwConf
		}
	}
	for _, role := range p.Summary.Roles {
		var ids []string
		for id, r := range roleOf {
			if r == role {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		if len(ids) == 0 {
			continue
		}
		target, why := c.exportTarget(role, ids, byFile, fileNames)
		if b := c.blockedAt(target); b != "" {
			for _, id := range ids {
				notPatched(id, b)
			}
			continue
		}
		edits, notes, err := c.mergeExportRole(p, role, target, ufwCovered)
		for _, id := range ids {
			f := &plan.Findings[findingOf[id]]
			if f.NotPatched != "" {
				continue
			}
			if err != nil {
				f.NotPatched = err.Error()
				continue
			}
			f.Edits = append(f.Edits, fmt.Sprintf("add to %s %s", c.rel(target), why))
			f.Edits = append(f.Edits, edits...)
			if strings.HasPrefix(id, "FirewallRule/") {
				f.Notes = append(f.Notes, notes...)
			}
		}
	}
	for id := range only {
		if roleOf[id] == "" {
			notPatched(id, "the export writes no task for it")
		}
	}
}

// ufwCovered reports whether every ufw rule and default policy of every
// host is managed by the project or written by this codify (exported
// lists the objects the export wrote, by host): only then may a task
// enable ufw, since ufw on with a rule or a policy missing could shut
// the user out.
func (c *codifier) ufwCovered(exported map[string][]string) bool {
	for _, h := range c.hosts {
		written := map[string]bool{}
		for _, id := range exported[h.Host] {
			written[id] = true
		}
		managed := map[string]bool{}
		for _, o := range h.Check.Objects {
			if o.State != StateForgotten {
				managed[o.ID] = true
			}
		}
		for _, it := range h.Objects.Items {
			id := it.Kind + "/" + it.ID
			entry := statusString(&it, "entry")
			if it.Kind == "FirewallRule" && statusString(&it, "backend") == "ufw" && (entry == "rule" || entry == "policy") &&
				!managed[id] && !written[id] {
				return false
			}
		}
	}
	return true
}

// exportTarget returns the tasks file of the project's role that manages
// the same kind of thing as the objects, else a new role's.
func (c *codifier) exportTarget(role string, ids []string, byFile map[string][]Claim, names []string) (string, string) {
	kinds := map[string]bool{}
	services := map[string]bool{}
	for _, id := range ids {
		k, ident, _ := strings.Cut(id, "/")
		kinds[k] = true
		if k == "Service" {
			services[strings.TrimSuffix(ident, ".service")] = true
		}
	}
	for _, f := range names {
		for _, cl := range byFile[f] {
			if cl.Kind == "Service" && services[strings.TrimSuffix(cl.ID, ".service")] {
				return f, fmt.Sprintf("(the role that manages the %s service)", strings.TrimSuffix(cl.ID, ".service"))
			}
		}
	}
	if len(services) == 0 {
		for _, f := range names {
			for _, cl := range byFile[f] {
				if kinds[cl.Kind] && cl.Kind != "File" {
					return f, fmt.Sprintf("(the role that manages %s objects)", cl.Kind)
				}
			}
		}
	}
	return c.newRoleIfAllowed(role)
}

// mergeExportRole adds an export role's tasks, handlers, files and the
// values its tasks still name to a role of the project. It returns where
// the edits go besides the tasks, and notes.
func (c *codifier) mergeExportRole(p *Project, role, target string, ufwCovered bool) (edits, notes []string, err error) {
	dir := "roles/" + role + "/"
	defaults := map[string]*yaml.Node{}
	if b := p.Files[dir+"defaults/main.yml"]; b != nil {
		if root, err := parseYAML(b); err == nil && root.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(root.Content); i += 2 {
				defaults[root.Content[i].Value] = root.Content[i+1]
			}
		}
	}
	troot, err := parseYAML(p.Files[dir+"tasks/main.yml"])
	if err != nil || troot.Kind != yaml.SequenceNode {
		return nil, nil, fmt.Errorf("the export's tasks could not be read")
	}
	// A service's state goes after its other tasks.
	if b := p.Files[dir+"tasks/"+startFile]; b != nil {
		sroot, err := parseYAML(b)
		if err != nil || sroot.Kind != yaml.SequenceNode {
			return nil, nil, fmt.Errorf("the export's tasks could not be read")
		}
		troot.Content = append(troot.Content, sroot.Content...)
	}
	// The ufw task that enables it, only when every rule is in the roles.
	var kept []*yaml.Node
	for _, t := range troot.Content {
		if u := mapValue(t, "community.general.ufw"); u != nil && mapValue(u, "state") != nil && mapValue(u, "state").Value == "enabled" {
			if c.ufwEnabled {
				continue
			}
			if !ufwCovered {
				notes = append(notes, "ufw is on on the host, but not every ufw rule and default policy is in your roles: no task enables it; add the others, then enable it")
				continue
			}
			removeKey(t, "when")
		}
		kept = append(kept, t)
	}
	troot.Content = kept
	inline(troot, defaults)
	var tasks bytes.Buffer
	for _, t := range troot.Content {
		// The export's file comments describe its own role, not the
		// user's.
		t.HeadComment = ""
		tasks.WriteString(yamlText([]any{rawNode{t}}))
	}
	if tasks.Len() == 0 {
		return nil, notes, fmt.Errorf("the export writes no task for it")
	}
	c.appends[target] = append(c.appends[target], tasks.String())
	roleDirPath := roleDir(target)
	// Handlers, with their values written in as the tasks' are.
	handlers := ""
	if hb := p.Files[dir+"handlers/main.yml"]; hb != nil {
		if hroot, err := parseYAML(hb); err == nil && hroot.Kind == yaml.SequenceNode {
			inline(hroot, defaults)
			var hs bytes.Buffer
			for _, h := range hroot.Content {
				h.HeadComment = ""
				hs.WriteString(yamlText([]any{rawNode{h}}))
			}
			handlers = hs.String()
			edits = append(edits, c.addHandlers(roleDirPath, []byte("---\n"+handlers))...)
		}
	}
	// Values the tasks and handlers still name: secrets left to define,
	// Vault values and values that differ between hosts.
	text := tasks.String() + handlers
	for name, v := range defaults {
		if regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`).MatchString(text) {
			c.appendDefaultNode(roleDirPath, name, v)
		}
	}
	for _, h := range c.hosts {
		hb := p.Files["host_vars/"+h.Host+".yml"]
		root, err := parseYAML(hb)
		if err != nil || root.Kind != yaml.MappingNode {
			continue
		}
		for i := 0; i+1 < len(root.Content); i += 2 {
			if name := root.Content[i].Value; strings.Contains(text, name) {
				c.hostVars[h.Host] = append(c.hostVars[h.Host], kv{name, rawNode{root.Content[i+1]}})
			}
		}
	}
	// Files and host files.
	paths := make([]string, 0, len(p.Files))
	for k := range p.Files {
		paths = append(paths, k)
	}
	sort.Strings(paths)
	for _, k := range paths {
		var dst string
		switch {
		case strings.HasPrefix(k, dir+"files/"):
			dst = filepath.Join(roleDirPath, "files", filepath.FromSlash(strings.TrimPrefix(k, dir+"files/")))
		case strings.HasPrefix(k, "host_files/") && strings.Contains(text, "host_files"):
			dst = filepath.Join(c.opts.Root, filepath.FromSlash(k))
		default:
			continue
		}
		if old, err := c.readFile(dst); err == nil && !bytes.Equal(old, p.Files[k]) {
			return nil, notes, fmt.Errorf("%s already exists with other content", c.rel(dst))
		}
		c.created[dst] = p.Files[k]
		edits = append(edits, c.rel(dst)+" (the server's file)")
	}
	return edits, notes, nil
}

// rawNode is a parsed YAML node written as it is.
type rawNode struct{ n *yaml.Node }

func removeKey(m *yaml.Node, key string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
			return
		}
	}
}

// inline replaces each scalar that names one value of defaults, a list
// or a plain value, by the value: the tasks then hold their values, as a
// user writes them. Secrets (a variable left to define, a Vault value)
// stay variables.
func inline(n *yaml.Node, defaults map[string]*yaml.Node) {
	for i, ch := range n.Content {
		if ch.Kind == yaml.ScalarNode {
			if m := simpleVar.FindStringSubmatch(ch.Value); m != nil {
				if v, ok := defaults[m[1]]; ok && v.Tag != "!vault" && !strings.Contains(v.Value, "undef(") {
					cp := *v
					cp.Line, cp.Column = 0, 0
					n.Content[i] = &cp
				}
			}
			continue
		}
		inline(ch, defaults)
	}
}

// appendDefaultNode adds a value, as the export wrote it, to a role's
// defaults.
func (c *codifier) appendDefaultNode(role, k string, v *yaml.Node) {
	file := filepath.Join(role, "defaults", "main.yml")
	text := yamlText(omap{{k, rawNode{v}}})
	if b, err := c.readFile(file); err == nil {
		if root, err := parseYAML(b); err == nil && root.Kind == yaml.MappingNode && len(root.Content) > 0 && root.Style&yaml.FlowStyle == 0 {
			if mapValue(root, k) == nil {
				c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editAppend, Text: text})
			}
			return
		}
		if c.created[file] != nil {
			c.created[file] = append(c.created[file], text...)
			return
		}
		if len(bytes.TrimSpace(b)) > 0 && string(bytes.TrimSpace(b)) != "---" {
			return
		}
	}
	c.created[file] = append([]byte("---\n"), text...)
}

// addHandlers adds the export's handlers that the role lacks, by name.
func (c *codifier) addHandlers(role string, hb []byte) []string {
	hroot, err := parseYAML(hb)
	if err != nil || hroot.Kind != yaml.SequenceNode {
		return nil
	}
	file := filepath.Join(role, "handlers", "main.yml")
	have := map[string]bool{}
	var existing *yaml.Node
	if b, err := c.readFile(file); err == nil {
		if r, err := parseYAML(b); err == nil && r.Kind == yaml.SequenceNode {
			existing = r
			for _, h := range r.Content {
				if n := mapValue(h, "name"); n != nil {
					have[n.Value] = true
				}
			}
		}
	}
	var text strings.Builder
	for _, h := range hroot.Content {
		if n := mapValue(h, "name"); n != nil && have[n.Value] {
			continue
		}
		text.WriteString(yamlText([]any{rawNode{h}}))
	}
	if text.Len() == 0 {
		return nil
	}
	switch {
	case existing != nil && len(existing.Content) > 0:
		c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editAppend, Text: text.String()})
	case c.created[file] != nil:
		c.created[file] = append(c.created[file], text.String()...)
	default:
		if _, err := os.Stat(file); err == nil {
			return nil
		}
		c.created[file] = []byte("---\n" + text.String())
	}
	return []string{c.rel(file) + " (its handlers)"}
}

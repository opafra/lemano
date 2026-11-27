// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/linediff"
)

// CodifyHost is one host of a check, with what codify needs to propose
// edits: the comparison, the host's objects, the results of its tasks and
// the content of its files that the content rules let Lemano show.
type CodifyHost struct {
	Host    string
	Check   HostCheck
	Objects *v1alpha1.ObjectList
	Tasks   []TaskResult
	// Contents holds the content of files, by path, as the store gives
	// it under the content rules of a diff.
	Contents map[string]v1alpha1.FileContent
	// Secrets holds, with --with-secrets only, the content of the files
	// the rules keep hidden: it is written only encrypted with Vault.
	Secrets map[string]v1alpha1.FileContent
	// Hidden holds the content of the files the rules keep hidden, read
	// in memory to tell whether it changed. It is never shown, logged
	// or written.
	Hidden map[string]v1alpha1.FileContent
	// ContentKey is the key of the run's keyed hashes of inline content
	// (see [ContentHMAC]); empty when the plugin had none.
	ContentKey []byte
}

// CodifyOptions say where the project is and which findings to codify.
type CodifyOptions struct {
	// Root is the project's folder: the folder of the first playbook.
	// Files outside it (roles installed from Galaxy or a collection) are
	// never edited.
	Root string
	// Playbooks are the playbooks of the check, by absolute path.
	Playbooks []string
	// Only and Skip narrow the findings by object name ("Kind/identity"
	// or the identity alone).
	Only, Skip []string
	// Vault, when set, encrypts the content of a file Lemano does not
	// show as an Ansible Vault value; nil leaves it a variable to define.
	Vault func(plain []byte) (string, error)
	// Plays are the playbooks' plays with every host they target, whatever
	// the limit: a place a host outside the check also uses is not changed.
	Plays []ScanPlay
}

// Finding is one object that is not in sync, and the edit codify
// proposes for it.
type Finding struct {
	N     int      `json:"n"`
	State string   `json:"state"`
	ID    string   `json:"id"`
	Hosts []string `json:"hosts"`
	// Role is the role of the task that manages the object.
	Role string `json:"role,omitempty"`
	// Attribution says who or what changed the object, and when.
	Attribution string `json:"attribution,omitempty"`
	// Changes are the fields that differ, as "field: role -> server".
	Changes []string `json:"changes,omitempty"`
	// Diff is the content diff from the role's side to the server's, or
	// NotShown the reason it is not shown.
	Diff     string `json:"diff,omitempty"`
	NotShown string `json:"notShown,omitempty"`
	// ContentChanged says whether the file's content differs from what
	// the task writes: absent when it could not be compared.
	ContentChanged *bool `json:"contentChanged,omitempty"`
	// Edits says where each edit goes; NotPatched why the finding is
	// listed and not patched.
	Edits      []string `json:"edits,omitempty"`
	NotPatched string   `json:"notPatched,omitempty"`
	// Notes are remarks on the edits, such as an override.
	Notes []string `json:"notes,omitempty"`
	// Left is set for a finding --only or --skip left out.
	Left bool `json:"left,omitempty"`
}

// FileEdit is the new content of a file of the project; Old is nil for a
// new file.
type FileEdit struct {
	Old, New []byte
}

// CodifyPlan is the edits codify proposes.
type CodifyPlan struct {
	Findings []Finding `json:"findings"`
	// Files are the edited files, by path relative to the project root.
	Files map[string]FileEdit `json:"-"`
}

// Edited returns the paths of the edited files, sorted.
func (p *CodifyPlan) Edited() []string {
	out := make([]string, 0, len(p.Files))
	for k := range p.Files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// codifier builds a plan.
type codifier struct {
	opts  CodifyOptions
	hosts []CodifyHost
	// ufwEnabled is set when a task of the project enables ufw.
	ufwEnabled bool
	// yamlEdits and textEdits are the edits of each file, by absolute
	// path; created holds new files.
	yamlEdits map[string][]yamlEdit
	lineEdits map[string]map[int]lineEdit
	created   map[string][]byte
	appends   map[string][]string // tasks to add to a tasks file
	newRoles  []string
	// hostVars holds the values to set per host.
	hostVars map[string][]kv
	// varTags holds the YAML type of each variable's definition.
	varTags map[string]string
	// editKind is the edit a value is written with: a replacement, or a
	// Vault value for the lines of a file that may hold secrets.
	editKind yamlEditKind
}

// lineEdit replaces a line of a text file (a template) by lines; an
// empty list removes it.
type lineEdit struct {
	lines []string
}

// Codify plans the edits that make the roles describe the servers.
func Codify(hosts []CodifyHost, opts CodifyOptions) (*CodifyPlan, error) {
	c := &codifier{opts: opts, hosts: hosts, yamlEdits: map[string][]yamlEdit{}, lineEdits: map[string]map[int]lineEdit{},
		created: map[string][]byte{}, appends: map[string][]string{}, hostVars: map[string][]kv{}}
	plan := &CodifyPlan{Findings: []Finding{}, Files: map[string]FileEdit{}}
	type key struct{ state, id string }
	var order []key
	byKey := map[key][]int{} // indexes of hosts
	for i, h := range hosts {
		for _, o := range h.Check.Objects {
			if o.State == StateInSync {
				continue
			}
			k := key{o.State, o.ID}
			if _, ok := byKey[k]; !ok {
				order = append(order, k)
			}
			byKey[k] = append(byKey[k], i)
		}
	}
	forgotten := map[string][]forgottenItem{}
	for n, k := range order {
		f := Finding{N: n + 1, State: k.state, ID: k.id}
		var objs []*CheckedObject
		for _, i := range byKey[k] {
			f.Hosts = append(f.Hosts, hosts[i].Host)
			objs = append(objs, checked(&hosts[i].Check, k.id))
		}
		if objs[0].Task != nil {
			f.Role = objs[0].Task.Role
		}
		for _, o := range objs {
			if s := attributionText(o.Attribution); s != "" {
				f.Attribution = s
				break
			}
		}
		if !selectedFinding(k.id, opts) {
			f.Left = true
			plan.Findings = append(plan.Findings, f)
			continue
		}
		switch k.state {
		case StateDrifted:
			c.drifted(&f, byKey[k])
		case StateMissing:
			c.missing(&f, byKey[k])
		case StateForgotten:
			if it, why := c.forgottenItem(&f, byKey[k]); why != "" {
				f.NotPatched = why
			} else {
				it.finding = len(plan.Findings)
				forgotten[it.kind] = append(forgotten[it.kind], it)
			}
		}
		plan.Findings = append(plan.Findings, f)
	}
	c.placeForgotten(plan, forgotten)
	if err := c.render(plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// selectedFinding reports whether --only and --skip keep an object.
func selectedFinding(id string, o CodifyOptions) bool {
	match := func(names []string) bool {
		_, ident, _ := strings.Cut(id, "/")
		for _, n := range names {
			if n == id || n == ident {
				return true
			}
		}
		return false
	}
	if len(o.Only) > 0 && !match(o.Only) {
		return false
	}
	return !match(o.Skip)
}

func checked(h *HostCheck, id string) *CheckedObject {
	for i := range h.Objects {
		if h.Objects[i].ID == id {
			return &h.Objects[i]
		}
	}
	return nil
}

// taskFor returns the result of the task that manages object id on a
// host: the one its CheckedObject names, and in a loop the item whose
// claims name the object.
func taskFor(h *CodifyHost, o *CheckedObject) *TaskResult {
	if o == nil || o.Task == nil {
		return nil
	}
	var first *TaskResult
	for i := range h.Tasks {
		t := &h.Tasks[i]
		if t.Path != o.Task.Path || t.Name != o.Task.Name {
			continue
		}
		if first == nil {
			first = t
		}
		claims, _ := Claims(*t)
		for _, cl := range claims {
			if cl.ID != "" && cl.Kind+"/"+cl.ID == o.ID {
				return t
			}
		}
	}
	return first
}

func object(h *CodifyHost, id string) *v1alpha1.ObjectItem {
	for i := range h.Objects.Items {
		it := &h.Objects.Items[i]
		if it.Kind+"/"+it.ID == id {
			return it
		}
	}
	return nil
}

// inProject reports whether p is inside the project's folder.
func (c *codifier) inProject(p string) bool {
	rel, err := filepath.Rel(c.opts.Root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func (c *codifier) rel(p string) string {
	r, err := filepath.Rel(c.opts.Root, p)
	if err != nil {
		return p
	}
	return filepath.ToSlash(r)
}

// notInProject is why a file of a role installed from elsewhere is never
// edited.
const notInProject = "the role is installed outside the project (from Galaxy or a collection): " +
	"its files are never edited, since the next install would overwrite them"

// splitPlace splits a task's place, file:line.
func splitPlace(p string) (string, int, bool) {
	i := strings.LastIndex(p, ":")
	if i < 0 {
		return "", 0, false
	}
	n, err := strconv.Atoi(p[i+1:])
	return p[:i], n, err == nil
}

// roleDir returns the folder of the role whose tasks file holds a task.
func roleDir(taskFile string) string {
	d := filepath.Dir(taskFile)
	if filepath.Base(d) == "tasks" {
		return filepath.Dir(d)
	}
	return ""
}

// readFile reads a file of the project, once.
func (c *codifier) readFile(p string) ([]byte, error) {
	if b, ok := c.created[p]; ok {
		return b, nil
	}
	return os.ReadFile(p) //nolint:gosec // a file of the user's own project
}

// taskNode finds the task that starts at line in a tasks file or a
// playbook, and returns its path from the document root.
func taskNode(root *yaml.Node, line int) ([]any, *yaml.Node) {
	var walk func(n *yaml.Node, path []any) ([]any, *yaml.Node)
	walk = func(n *yaml.Node, path []any) ([]any, *yaml.Node) {
		switch n.Kind {
		case yaml.SequenceNode:
			for i, it := range n.Content {
				p := append(slices.Clone(path), i)
				if it.Kind == yaml.MappingNode && it.Line == line {
					return p, it
				}
				if r, m := walk(it, p); m != nil {
					return r, m
				}
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				switch n.Content[i].Value {
				case "tasks", "pre_tasks", "post_tasks", "handlers", "block", "rescue", "always":
					if r, m := walk(n.Content[i+1], append(slices.Clone(path), n.Content[i].Value)); m != nil {
						return r, m
					}
				}
			}
		}
		return nil, nil
	}
	return walk(root, nil)
}

// moduleArgs returns the key of a task's module and its arguments'
// mapping.
func moduleArgs(task *yaml.Node, action string) (string, *yaml.Node) {
	short := action
	if i := strings.LastIndex(action, "."); i >= 0 {
		short = action[i+1:]
	}
	names := []string{action, short, "ansible.builtin." + short, "ansible.legacy." + short}
	for i := 0; i+1 < len(task.Content); i += 2 {
		if slices.Contains(names, task.Content[i].Value) {
			return task.Content[i].Value, task.Content[i+1]
		}
	}
	return "", nil
}

func mapValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func parseYAML(b []byte) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) != 1 {
		return nil, errors.New("not a single YAML document")
	}
	return doc.Content[0], nil
}

var simpleVar = regexp.MustCompile(`^\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}$`)

func isTemplated(s string) bool {
	return strings.Contains(s, "{{") || strings.Contains(s, "{%") || strings.Contains(s, "{#")
}

// argEdit is a change of one argument of a task, to the server's value.
type argEdit struct {
	arg string
	// values holds the server's value on each host of the finding.
	values map[string]string
}

// driftSpec is an argument of a task codify can set from the server: how
// to read the server's value, compare it with the task's and write it as
// the task writes its own.
type driftSpec struct {
	arg    string
	server func(it *v1alpha1.ObjectItem) (string, bool)
	same   func(task, server string) bool
	write  func(form, server string) string
}

func statusField(key string) func(*v1alpha1.ObjectItem) (string, bool) {
	return func(it *v1alpha1.ObjectItem) (string, bool) {
		switch v := it.Status[key].(type) {
		case string:
			return v, v != ""
		case float64:
			return strconv.FormatFloat(v, 'f', -1, 64), true
		case []any:
			var parts []string
			for _, x := range v {
				if s, ok := x.(string); ok {
					parts = append(parts, s)
				}
			}
			return strings.Join(parts, ","), true
		}
		return "", false
	}
}

func equalText(a, b string) bool {
	return strings.Join(strings.Fields(a), " ") == strings.Join(strings.Fields(b), " ")
}

func asIs(_, server string) string { return server }

// sameSet compares two comma lists as sets.
func sameSet(a, b string) bool {
	x, y := splitNames(a), splitNames(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// boolLike writes a boolean the way the task writes its own (yes/no or
// true/false).
func boolLike(form, server string) string {
	b := server == "true"
	switch strings.ToLower(form) {
	case "yes", "no":
		if b {
			return "yes"
		}
		return "no"
	}
	return strconv.FormatBool(b)
}

func sameBool(task, server string) bool {
	t := isTrue(task) || task == "on" || task == "1"
	return t == (server == "true")
}

// unitEnabled and unitState read a service's state as the service
// module's enabled and state arguments say it.
func unitEnabled(it *v1alpha1.ObjectItem) (string, bool) {
	switch statusString(it, "unitFileState") {
	case "enabled":
		return "true", true
	case "disabled":
		return "false", true
	}
	return "", false
}

func unitState(it *v1alpha1.ObjectItem) (string, bool) {
	switch statusString(it, "activeState") {
	case "active":
		return "started", true
	case "inactive", "failed":
		return "stopped", true
	}
	return "", false
}

func sameState(task, server string) bool {
	return task == server || server == "started" && (task == "restarted" || task == "reloaded")
}

func sameModeText(task, server string) bool { return task == server || sameMode(task, server) }

// driftFields are, by kind, the arguments codify sets from the server.
// Cron commands and mount options can hold secrets, which Lemano keeps
// only as keyed hashes: they are never written.
var driftFields = map[string][]driftSpec{
	"File": {
		{"mode", statusField("mode"), sameModeText, modeLike},
		{"owner", statusField("owner"), equalText, asIs},
		{"group", statusField("group"), equalText, asIs},
	},
	"Service": {
		{"enabled", unitEnabled, sameBool, boolLike},
		{"state", unitState, sameState, asIs},
	},
	"User": {
		{"shell", statusField("shell"), equalText, asIs},
		{"home", statusField("home"), equalText, asIs},
		{"groups", statusField("groups"), sameSet, asIs},
	},
	"Sysctl": {
		{"value", statusField("persisted"), equalText, asIs},
	},
}

func specNames(specs []driftSpec) string {
	var out []string
	for _, s := range specs {
		out = append(out, s.arg)
	}
	return strings.Join(out, ", ")
}

func sameMode(a, b string) bool {
	x, err1 := strconv.ParseUint(a, 8, 32)
	y, err2 := strconv.ParseUint(b, 8, 32)
	return err1 == nil && err2 == nil && x == y
}

// modeLike writes the server's mode the way the task writes its own.
func modeLike(task, server string) string {
	s := strings.TrimLeft(server, "0")
	for len(s) < 3 {
		s = "0" + s
	}
	if len(task) == 4 && len(s) == 3 {
		return "0" + s
	}
	return s
}

// drifted plans the edits of a drifted object.
func (c *codifier) drifted(f *Finding, hostIdx []int) {
	kind, ident, _ := strings.Cut(f.ID, "/")
	if kind == "Package" {
		c.driftedPin(f, hostIdx, ident)
		return
	}
	specs := driftFields[kind]
	if specs == nil {
		f.NotPatched = "codify does not edit " + kind + " tasks: change this task by hand"
		return
	}
	h0 := &c.hosts[hostIdx[0]]
	t := taskFor(h0, checked(&h0.Check, f.ID))
	if t == nil {
		f.NotPatched = "the task's result was not found"
		return
	}
	edited := false
	var whyNot []string
	for _, sp := range specs {
		fa := [1]string{sp.arg}
		// The value as the task's file writes it: the resolved value
		// when the task writes a variable.
		form := c.sourceArg(t, fa[0])
		want := t.Args[fa[0]]
		if want == "" && !isTemplated(form) {
			want = form
		}
		if want == "" {
			continue
		}
		if form == "" || isTemplated(form) {
			form = want
		}
		ae := argEdit{arg: fa[0], values: map[string]string{}}
		differ := false
		for _, i := range hostIdx {
			h := &c.hosts[i]
			it := object(h, f.ID)
			if it == nil {
				continue
			}
			got, ok := sp.server(it)
			ht := taskFor(h, checked(&h.Check, f.ID))
			w := want
			if ht != nil && ht.Args[fa[0]] != "" {
				w = ht.Args[fa[0]]
			}
			if ok && !sp.same(w, got) {
				differ = true
				ae.values[h.Host] = sp.write(form, got)
			}
		}
		if !differ {
			continue
		}
		f.Changes = append(f.Changes, fmt.Sprintf("%s: %s -> %s", fa[0], want, firstValue(ae.values)))
		where, note, why := c.editArg(t, ae)
		if why != "" {
			whyNot = append(whyNot, why)
			continue
		}
		f.Edits = append(f.Edits, where)
		if note != "" {
			f.Notes = append(f.Notes, note)
		}
		edited = true
	}
	if kind == "File" {
		if done, why := c.driftedContent(f, hostIdx, t, ident); done {
			edited = true
		} else if why != "" {
			whyNot = append(whyNot, why)
		}
		if done, why := c.driftedLines(f, hostIdx, ident); done {
			edited = true
		} else if why != "" {
			whyNot = append(whyNot, why)
		}
	}
	if !edited {
		if len(whyNot) == 0 {
			whyNot = append(whyNot, "codify found nothing it edits in the task (for this kind: "+specNames(specs)+")")
		}
		f.NotPatched = strings.Join(whyNot, "; ")
	} else if len(whyNot) > 0 {
		f.Notes = append(f.Notes, "not patched: "+strings.Join(whyNot, "; "))
	}
}

// sourceArg returns an argument of a task's module as its file writes
// it, or "" when it does not write it as a scalar.
func (c *codifier) sourceArg(t *TaskResult, arg string) string {
	file, line, ok := splitPlace(t.Path)
	if !ok {
		return ""
	}
	src, err := c.readFile(file)
	if err != nil {
		return ""
	}
	root, err := parseYAML(src)
	if err != nil {
		return ""
	}
	_, task := taskNode(root, line)
	if task == nil {
		return ""
	}
	_, args := moduleArgs(task, t.Action)
	if n := mapValue(args, arg); n != nil && n.Kind == yaml.ScalarNode {
		return n.Value
	}
	return ""
}

func firstValue(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return ""
	}
	return m[keys[0]]
}

// allHostsOf returns the hosts whose results hold a task, by place.
func (c *codifier) allHostsOf(place, name string) []string {
	var out []string
	for _, h := range c.hosts {
		for _, t := range h.Tasks {
			if t.Path == place && t.Name == name {
				out = append(out, h.Host)
				break
			}
		}
	}
	return out
}

// others returns the hosts outside the check that run a task at place,
// or a task of the file place names: a run that is not limited.
func (c *codifier) others(place string) []string {
	var out []string
	for _, h := range HostsOf(c.opts.Plays, place) {
		checked := false
		for _, ch := range c.hosts {
			checked = checked || ch.Host == h
		}
		if !checked {
			out = append(out, h)
		}
	}
	return out
}

// protected says which hosts outside the check an edit leaves alone.
func protected(others []string) string {
	return "also used by " + strings.Join(others, ", ") + ": not changed there"
}

// uniform reports whether every host that runs the task has the same
// new value, so that one edit of the role is right for all of them.
func (c *codifier) uniform(t *TaskResult, values map[string]string) bool {
	if len(c.others(t.Path)) > 0 {
		return false
	}
	all := c.allHostsOf(t.Path, t.Name)
	if len(values) != len(all) {
		return false
	}
	v := firstValue(values)
	for _, x := range values {
		if x != v {
			return false
		}
	}
	return true
}

// editArg plans the change of one argument of a task: where it is
// written, a literal in the task or a variable, and returns where the
// edit goes, a note, or why it is not patched.
func (c *codifier) editArg(t *TaskResult, ae argEdit) (where, note, why string) {
	file, line, ok := splitPlace(t.Path)
	if !ok {
		return "", "", "the task's place is not known"
	}
	src, err := c.readFile(file)
	if err != nil {
		return "", "", "the task's file could not be read"
	}
	root, err := parseYAML(src)
	if err != nil {
		return "", "", "the task's file does not parse"
	}
	tpath, task := taskNode(root, line)
	if task == nil {
		return "", "", fmt.Sprintf("no task starts at %s:%d", c.rel(file), line)
	}
	key, args := moduleArgs(task, t.Action)
	n := mapValue(args, ae.arg)
	if n == nil || n.Kind != yaml.ScalarNode {
		return "", "", fmt.Sprintf("the task does not write %s as a YAML key of its module", ae.arg)
	}
	if !isTemplated(n.Value) {
		if !c.inProject(file) {
			return "", "", notInProject
		}
		if !c.uniform(t, ae.values) {
			if o := c.others(t.Path); len(o) > 0 {
				return "", "", fmt.Sprintf("%s is a literal of a task %s; make it a variable, then run codify again", ae.arg, protected(o))
			}
			return "", "", fmt.Sprintf("%s differs between the hosts that run the task, and the task writes it as a literal: "+
				"make it a variable, then run codify again", ae.arg)
		}
		c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: c.editKind, Path: append(slices.Clone(tpath), key, ae.arg), Value: firstValue(ae.values)})
		return fmt.Sprintf("%s:%d %s (a literal)", c.rel(file), n.Line, ae.arg), "", ""
	}
	m := simpleVar.FindStringSubmatch(n.Value)
	if m == nil {
		return "", "", fmt.Sprintf("%s is a Jinja expression (%s): change it by hand", ae.arg, n.Value)
	}
	return c.editVar(m[1], t.Args[ae.arg], t.Origins[ae.arg], roleDir(file), ae.values, t)
}

// varPlace is where a variable is defined: a file and the path of its
// key.
type varPlace struct {
	file  string
	path  []any
	line  int
	value string
	tag   string
}

// editVar plans the change of a variable to the server's values. old is
// its value as the task used it; hint is where Ansible says it came
// from.
func (c *codifier) editVar(name, old, hint, role string, values map[string]string, t *TaskResult) (where, note, why string) {
	tag := c.varTag(name, role)
	if !c.uniform(t, values) {
		var hs []string
		for h, v := range values {
			c.hostVars[h] = append(c.hostVars[h], kv{name, c.hostValue(v, tag)})
			hs = append(hs, h)
		}
		sort.Strings(hs)
		if o := c.others(t.Path); len(o) > 0 {
			return fmt.Sprintf("host_vars/%s.yml %s (%s)", strings.Join(hs, ", host_vars/"), name, protected(o)), "", ""
		}
		return fmt.Sprintf("host_vars/%s.yml %s (the value differs on these hosts only)", strings.Join(hs, ", host_vars/"), name), "", ""
	}
	value := firstValue(values)
	if p, ok := c.confirmHint(name, old, hint); ok {
		if !c.inProject(p.file) {
			return c.override(name, values, "defined in a role installed outside the project")
		}
		c.yamlEdits[p.file] = append(c.yamlEdits[p.file], yamlEdit{Kind: c.editKind, Path: p.path, Value: value})
		return fmt.Sprintf("%s:%d %s (where Ansible says it was defined, confirmed)", c.rel(p.file), p.line, name), "", ""
	}
	places := c.standardPlaces(role)
	var found []varPlace
	for _, file := range places {
		if p, ok := definedIn(c, file, name); ok {
			found = append(found, p)
			if !strings.Contains(filepath.ToSlash(file), "/group_vars/") {
				break
			}
		}
	}
	switch {
	case len(found) == 0:
		return c.override(name, values, "not defined in the standard places (it may come from set_fact, extra vars or an inventory plugin)")
	case len(found) > 1 && strings.Contains(filepath.ToSlash(found[0].file), "/group_vars/"):
		return c.override(name, values, "defined in several group_vars files")
	case found[0].value != old && old != "":
		return c.override(name, values, "the value found in "+c.rel(found[0].file)+" is not the one the task used")
	case !c.inProject(found[0].file):
		return c.override(name, values, "defined in a role installed outside the project")
	}
	p := found[0]
	c.yamlEdits[p.file] = append(c.yamlEdits[p.file], yamlEdit{Kind: c.editKind, Path: p.path, Value: value})
	return fmt.Sprintf("%s:%d %s (defined there, confirmed)", c.rel(p.file), p.line, name), "", ""
}

// varTag returns the YAML type of a variable's first definition in the
// standard places, so that a value set per host keeps it.
func (c *codifier) varTag(name, role string) string {
	if t, ok := c.varTags[name]; ok {
		return t
	}
	for _, file := range c.standardPlaces(role) {
		if p, ok := definedIn(c, file, name); ok {
			if c.varTags == nil {
				c.varTags = map[string]string{}
			}
			c.varTags[name] = p.tag
			return p.tag
		}
	}
	return ""
}

// typed returns v as the YAML type tag names, when it reads as one: a
// number stays a number and a boolean a boolean; else text.
func typed(v, tag string) any {
	switch tag {
	case "!!int":
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	case "!!float":
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			return f
		}
	case "!!bool":
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return v
}

// override sets a variable in host_vars for each host, with a note.
func (c *codifier) override(name string, values map[string]string, why string) (where, note, whyNot string) {
	var hs []string
	tag := c.varTag(name, "")
	for h, v := range values {
		c.hostVars[h] = append(c.hostVars[h], kv{name, c.hostValue(v, tag)})
		hs = append(hs, h)
	}
	sort.Strings(hs)
	return fmt.Sprintf("host_vars/%s.yml %s (an override)", strings.Join(hs, ", host_vars/"), name),
		fmt.Sprintf("%s: %s; codify sets it per host in host_vars, which wins over role defaults, group_vars and inventory values but not over extra vars or set_fact", name, why), ""
}

// confirmHint reads the file and line Ansible gave as a value's origin,
// and returns the definition there when the key holds the value.
func (c *codifier) confirmHint(name, old, hint string) (varPlace, bool) {
	file, line, ok := splitPlace(hint)
	if !ok || !filepath.IsAbs(file) {
		return varPlace{}, false
	}
	p, ok := definedIn(c, file, name)
	if !ok || p.line != line || p.value != old {
		return varPlace{}, false
	}
	return p, true
}

// definedIn returns where a vars file defines name at its top level.
func definedIn(c *codifier, file, name string) (varPlace, bool) {
	b, err := c.readFile(file)
	if err != nil {
		return varPlace{}, false
	}
	root, err := parseYAML(b)
	if err != nil || root.Kind != yaml.MappingNode {
		return varPlace{}, false
	}
	n := mapValue(root, name)
	if n == nil || n.Kind != yaml.ScalarNode {
		return varPlace{}, false
	}
	return varPlace{file: file, path: []any{name}, line: n.Line, value: n.Value, tag: n.ShortTag()}, true
}

// standardPlaces lists the files that may define a variable, from the
// highest precedence down, as Ansible reads them: the role's vars, the
// project's host_vars and group_vars, the role's defaults.
func (c *codifier) standardPlaces(role string) []string {
	var out []string
	add := func(p string) {
		if _, err := os.Stat(p); err == nil || c.created[p] != nil {
			out = append(out, p)
		}
	}
	yml := func(base string) {
		add(base + ".yml")
		add(base + ".yaml")
	}
	if role != "" {
		yml(filepath.Join(role, "vars", "main"))
	}
	for _, h := range c.hosts {
		yml(filepath.Join(c.opts.Root, "host_vars", h.Host))
	}
	groups, _ := filepath.Glob(filepath.Join(c.opts.Root, "group_vars", "*.y*ml"))
	sort.Slice(groups, func(i, j int) bool { // all last: it has the lowest precedence of the groups
		return strings.HasPrefix(filepath.Base(groups[j]), "all.") && !strings.HasPrefix(filepath.Base(groups[i]), "all.")
	})
	out = append(out, groups...)
	if role != "" {
		yml(filepath.Join(role, "defaults", "main"))
	}
	return out
}

// driftedContent plans the change of a drifted file's content: a copy
// task's source file is replaced, a template's literal lines are
// patched.
func (c *codifier) driftedContent(f *Finding, hostIdx []int, t *TaskResult, path string) (bool, string) {
	short, _ := shortModule(t.Action)
	if short != "copy" && short != "template" {
		return false, ""
	}
	h0 := &c.hosts[hostIdx[0]]
	fc, ok := h0.Contents[path]
	if !ok {
		return false, ""
	}
	if fc.Data == nil {
		role := roleSide(t, short, filepath.Dir(c.opts.Playbooks[0]))
		var verdicts []*bool
		for _, i := range hostIdx {
			h := &c.hosts[i]
			verdicts = append(verdicts, hiddenVerdict(h, path, h.Contents[path], role, t.ContentHMAC))
		}
		f.ContentChanged = combineVerdicts(verdicts)
		f.NotShown = notShownText(fc, f.ContentChanged)
		if f.ContentChanged != nil && !*f.ContentChanged {
			return false, ""
		}
		return c.vaultedCopy(f, hostIdx, t, path)
	}
	for _, i := range hostIdx[1:] {
		if o := c.hosts[i].Contents[path]; !bytes.Equal(o.Data, fc.Data) {
			return false, "the content differs between the hosts: change it by hand"
		}
	}
	server := fc.Data
	file, _, _ := splitPlace(t.Path)
	role := roleDir(file)
	src := t.Args["src"]
	if src == "" {
		if short == "copy" {
			return false, "the task writes its content inline: change it by hand"
		}
		return false, ""
	}
	sub := "files"
	if short == "template" {
		sub = "templates"
	}
	srcPath := resolveSrc(src, role, sub, filepath.Dir(c.opts.Playbooks[0]))
	if srcPath == "" {
		return false, "the task's source file " + src + " was not found"
	}
	cur, err := c.readFile(srcPath)
	if err != nil {
		return false, "the task's source file could not be read"
	}
	if short == "copy" {
		if bytes.Equal(cur, server) {
			return false, ""
		}
		f.Diff = contentDiff(cur, server)
		if !c.inProject(srcPath) {
			return false, notInProject
		}
		c.created[srcPath] = slices.Clone(server)
		f.Edits = append(f.Edits, c.rel(srcPath)+" (the file the task copies, replaced)")
		return true, ""
	}
	if t.After == "" {
		f.NotShown = "the template's rendered content was not given by Ansible"
		return false, "the template's rendered content is not known"
	}
	after := []byte(t.After)
	if bytes.Equal(after, server) {
		return false, ""
	}
	f.Diff = contentDiff(after, server)
	if !c.inProject(srcPath) {
		return false, notInProject
	}
	return c.patchTemplate(f, srcPath, cur, after, server, t)
}

// AttachContentDiffs sets, on each drifted file a copy or template task
// manages, the content diff from what the task would write to what the
// host holds: the role's file for a copy, the rendered content Ansible
// gave for a template. The host's side follows the content rules of a
// diff; when they keep it hidden, NotShown says why.
func AttachContentDiffs(hosts []CodifyHost, playbooks []string) {
	pbDir := ""
	if len(playbooks) > 0 {
		pbDir = filepath.Dir(playbooks[0])
	}
	for hi := range hosts {
		h := &hosts[hi]
		for oi := range h.Check.Objects {
			o := &h.Check.Objects[oi]
			p, ok := strings.CutPrefix(o.ID, "File/")
			if !ok || o.State != StateDrifted {
				continue
			}
			t := taskFor(h, o)
			if t == nil {
				continue
			}
			short, _ := shortModule(t.Action)
			if short != "copy" && short != "template" {
				continue
			}
			fc, ok := h.Contents[p]
			if !ok {
				continue
			}
			role := roleSide(t, short, pbDir)
			if fc.Data == nil {
				o.ContentChanged = hiddenVerdict(h, p, fc, role, t.ContentHMAC)
				o.NotShown = notShownText(fc, o.ContentChanged)
				continue
			}
			if role != nil {
				changed := !bytes.Equal(role, fc.Data)
				o.ContentChanged = &changed
				if changed && !t.NoDiff {
					o.Diff = contentDiff(role, fc.Data)
				}
			} else if short == "template" {
				o.NotShown = "the template's rendered content was not given by Ansible, so the file is not compared"
			}
		}
	}
}

// roleSide returns what a copy or template task would write: the role's
// file for a copy with src:, the rendered content Ansible gave for a
// template. It is nil when that is not known, as for a copy of inline
// content.
func roleSide(t *TaskResult, short, pbDir string) []byte {
	switch {
	case short == "template" && t.After != "":
		return []byte(t.After)
	case short == "copy" && t.Args["src"] != "":
		file, _, _ := splitPlace(t.Path)
		if src := resolveSrc(t.Args["src"], roleDir(file), "files", pbDir); src != "" {
			b, err := os.ReadFile(src) //nolint:gosec // a file of the user's own project
			if err != nil {
				return nil
			}
			return b
		}
	}
	return nil
}

// vaultMagic starts a file Ansible Vault encrypted: Ansible decrypts it
// when it copies it, and Lemano does not, so it cannot be compared.
const vaultMagic = "$ANSIBLE_VAULT;"

// hiddenVerdict tells whether the content the rules keep hidden differs
// from the role's side, comparing in memory. It is nil when one side is
// not known: the host's was not read or is not text, the role's is not
// given or is encrypted.
func hiddenVerdict(h *CodifyHost, path string, fc v1alpha1.FileContent, role []byte, roleMAC string) *bool {
	if role == nil && (roleMAC == "" || len(h.ContentKey) == 0) || bytes.HasPrefix(role, []byte(vaultMagic)) {
		return nil
	}
	if !v1alpha1.ContentHidden(fc.Reason) {
		return nil
	}
	got, ok := h.Hidden[path]
	if !ok || got.Reason != "" {
		return nil
	}
	var changed bool
	if role != nil {
		changed = !bytes.Equal(role, got.Data)
	} else {
		changed = !hmac.Equal([]byte(ContentHMAC(h.ContentKey, got.Data)), []byte(roleMAC))
	}
	return &changed
}

// ContentHMAC is the keyed hash, in hex, by which the callback plugin
// names the inline content of a copy task: a plain hash of a short secret
// can be guessed, a keyed one with a key of the run alone cannot.
func ContentHMAC(key, data []byte) string {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return hex.EncodeToString(m.Sum(nil))
}

// combineVerdicts is the verdict for several hosts: changed if any host
// differs, not compared if any is unknown, else unchanged.
func combineVerdicts(vs []*bool) *bool {
	unknown := false
	for _, v := range vs {
		switch {
		case v == nil:
			unknown = true
		case *v:
			return v
		}
	}
	if unknown || len(vs) == 0 {
		return nil
	}
	return vs[0]
}

// vaulted returns a file's content encrypted with Vault, with
// --with-secrets, when every host holds the same; "" without.
func (c *codifier) vaulted(hostIdx []int, path string) (string, string) {
	if c.opts.Vault == nil {
		return "", ""
	}
	first := c.hosts[hostIdx[0]].Secrets[path]
	if first.Data == nil {
		return "", "the content is not stored: add it by hand"
	}
	for _, i := range hostIdx[1:] {
		if !bytes.Equal(c.hosts[i].Secrets[path].Data, first.Data) {
			return "", "the content differs between the hosts: add it by hand"
		}
	}
	v, err := c.opts.Vault(first.Data)
	if err != nil {
		return "", "could not encrypt it: " + err.Error()
	}
	return v, ""
}

// vaultedCopy replaces the file a copy task copies by the server's
// content encrypted with Vault, with --with-secrets: the copy module
// decrypts a Vault file it copies.
func (c *codifier) vaultedCopy(f *Finding, hostIdx []int, t *TaskResult, path string) (bool, string) {
	short, _ := shortModule(t.Action)
	if c.opts.Vault == nil || short != "copy" || t.Args["src"] == "" {
		return false, ""
	}
	v, why := c.vaulted(hostIdx, path)
	if why != "" {
		return false, why
	}
	file, _, _ := splitPlace(t.Path)
	srcPath := resolveSrc(t.Args["src"], roleDir(file), "files", filepath.Dir(c.opts.Playbooks[0]))
	if srcPath == "" {
		return false, "the task's source file " + t.Args["src"] + " was not found"
	}
	if !c.inProject(srcPath) {
		return false, notInProject
	}
	c.created[srcPath] = []byte(v + "\n")
	f.Edits = append(f.Edits, c.rel(srcPath)+" (the file the task copies, replaced, encrypted with Ansible Vault)")
	return true, ""
}

// notShownWhy says why a file's content is not shown.
func notShownWhy(fc v1alpha1.FileContent) string {
	reason := fc.Reason
	switch reason {
	case v1alpha1.ContentNotShownRestricted:
		return "only some users can read the file"
	case v1alpha1.ContentNotShownSensitive:
		return "the file may hold secrets"
	case v1alpha1.ContentNotShownSecret:
		return v1alpha1.ContentNotShownText(reason, fc.SecretRule)
	case v1alpha1.ContentNotShownBinary:
		return "binary"
	}
	return reason
}

// notShownText is the line for a file whose content is hidden: what the
// comparison found, and why the content is not shown. It is empty when
// the content did not change: there is nothing to say about it.
func notShownText(fc v1alpha1.FileContent, changed *bool) string {
	switch {
	case changed == nil:
		return "content not compared (not shown: " + notShownWhy(fc) + ")"
	case *changed:
		return "content changed (not shown: " + notShownWhy(fc) + ")"
	}
	return ""
}

// contentDiff is the line diff from the role's side to the server's, with
// the hunks and the cut of lemano diff.
func contentDiff(role, server []byte) string {
	r := linediff.Unified(role, server, linediff.Options{MaxLines: ContentDiffLines})
	s := r.Text
	if r.Omitted > 0 {
		s += fmt.Sprintf("(%d more lines not shown)\n", r.Omitted)
	}
	return s
}

// ContentDiffLines bounds a content diff, as lemano diff does.
const ContentDiffLines = 200

// resolveSrc finds a task's source file: in the role's files/ or
// templates/, then beside the playbook.
func resolveSrc(src, role, sub, playbookDir string) string {
	var cands []string
	if filepath.IsAbs(src) {
		cands = []string{src}
	} else {
		if role != "" {
			cands = append(cands, filepath.Join(role, sub, src), filepath.Join(role, src))
		}
		cands = append(cands, filepath.Join(playbookDir, sub, src), filepath.Join(playbookDir, src))
	}
	for _, p := range cands {
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func splitText(b []byte) []string {
	s := string(b)
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// varInLine matches a template line holding one variable between
// literal text.
var varInLine = regexp.MustCompile(`^([^{}]*)\{\{\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}([^{}]*)$`)

// patchTemplate patches a template where the changed lines are literal
// lines, or lines holding one variable whose value can be read back from
// the server's line. Each template line must render to one line.
func (c *codifier) patchTemplate(f *Finding, path string, tmpl, after, server []byte, t *TaskResult) (bool, string) {
	tl, al, sl := splitText(tmpl), splitText(after), splitText(server)
	if len(tl) != len(al) || bytes.Contains(tmpl, []byte("{%")) || bytes.Contains(tmpl, []byte("{#")) {
		return false, "the template has control blocks or lines that do not render one for one: the diff is shown, change it by hand"
	}
	hs, err := parseHunks(linediff.Unified(after, server, linediff.Options{}).Text)
	if err != nil {
		return false, err.Error()
	}
	edits := map[int]lineEdit{}
	var where []string
	for _, h := range hs {
		switch {
		case len(h.removed) == len(h.added):
			for k, ai := range h.removed {
				line, newLine := tl[ai], sl[h.added[k]]
				if !isTemplated(line) {
					if isTemplated(newLine) {
						return false, "the server's line would be read as Jinja"
					}
					edits[ai] = lineEdit{lines: []string{newLine}}
					where = append(where, fmt.Sprintf("%s:%d (a literal line)", c.rel(path), ai+1))
					continue
				}
				m := varInLine.FindStringSubmatch(line)
				if m == nil || !strings.HasPrefix(newLine, m[1]) || !strings.HasSuffix(newLine, m[3]) || len(newLine) < len(m[1])+len(m[3]) {
					return false, fmt.Sprintf("line %d of the template is a Jinja expression: change it by hand", ai+1)
				}
				oldV := strings.TrimSuffix(strings.TrimPrefix(al[ai], m[1]), m[3])
				newV := strings.TrimSuffix(strings.TrimPrefix(newLine, m[1]), m[3])
				vals := map[string]string{}
				for _, hn := range f.Hosts {
					vals[hn] = newV
				}
				w, note, why := c.editVar(m[2], oldV, "", roleDir(strings.Split(t.Path, ":")[0]), vals, t)
				if why != "" {
					return false, why
				}
				where = append(where, w)
				if note != "" {
					f.Notes = append(f.Notes, note)
				}
			}
		case len(h.removed) == 0:
			for _, ai := range h.added {
				if isTemplated(sl[ai]) {
					return false, "the server's line would be read as Jinja"
				}
			}
			at := h.afterLine - 1 // the template line the new lines follow
			if at < 0 {
				return false, "lines added at the top of the file: change it by hand"
			}
			e := edits[at]
			if e.lines == nil {
				e = lineEdit{lines: []string{tl[at]}}
			}
			for _, ai := range h.added {
				e.lines = append(e.lines, sl[ai])
			}
			edits[at] = e
			where = append(where, fmt.Sprintf("%s:%d (lines added after a line)", c.rel(path), at+1))
		case len(h.added) == 0:
			for _, ai := range h.removed {
				if isTemplated(tl[ai]) {
					return false, fmt.Sprintf("line %d of the template is a Jinja expression: change it by hand", ai+1)
				}
				edits[ai] = lineEdit{lines: []string{}}
			}
			where = append(where, fmt.Sprintf("%s:%d (literal lines removed)", c.rel(path), h.removed[0]+1))
		default:
			return false, "lines of the template were both changed and added: the diff is shown, change it by hand"
		}
	}
	if c.lineEdits[path] == nil {
		c.lineEdits[path] = map[int]lineEdit{}
	}
	for k, v := range edits {
		c.lineEdits[path][k] = v
	}
	f.Edits = append(f.Edits, where...)
	return len(where) > 0, ""
}

// textHunk is a change of a unified diff without context: the indexes (from
// 0) of the lines removed from the first text and added from the second,
// and the line of the first text the change follows (from 1).
type textHunk struct {
	removed, added []int
	afterLine      int
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// parseHunks reads the changes of a unified diff: each run of removed
// and added lines between context lines is one change.
func parseHunks(text string) ([]textHunk, error) {
	var out []textHunk
	var cur *textHunk
	ai, bi := 0, 0
	flush := func() {
		if cur != nil {
			out = append(out, *cur)
			cur = nil
		}
	}
	for _, l := range strings.Split(text, "\n") {
		if m := hunkHeader.FindStringSubmatch(l); m != nil {
			flush()
			a, _ := strconv.Atoi(m[1])
			b, _ := strconv.Atoi(m[3])
			ai, bi = max(a-1, 0), max(b-1, 0)
			if m[2] == "0" {
				ai = a // an empty range names the line before it
			}
			if m[4] == "0" {
				bi = b
			}
			continue
		}
		if l == "" {
			continue
		}
		switch l[0] {
		case ' ':
			flush()
			ai++
			bi++
		case '-':
			if cur == nil {
				cur = &textHunk{afterLine: ai}
			}
			cur.removed = append(cur.removed, ai)
			ai++
		case '+':
			if cur == nil {
				cur = &textHunk{afterLine: ai}
			}
			cur.added = append(cur.added, bi)
			bi++
		}
	}
	flush()
	return out, nil
}

// missing plans the removal of the task, or of its list item, that wants
// an object every checked host lacks.
func (c *codifier) missing(f *Finding, hostIdx []int) {
	h0 := &c.hosts[hostIdx[0]]
	o := checked(&h0.Check, f.ID)
	t := taskFor(h0, o)
	if t == nil {
		f.NotPatched = "the task's result was not found"
		return
	}
	if o := c.others(t.Path); len(o) > 0 {
		f.NotPatched = "the task is " + protected(o)
		return
	}
	all := c.allHostsOf(t.Path, t.Name)
	if len(all) != len(hostIdx) {
		f.NotPatched = fmt.Sprintf("missing on %d of the %d hosts that run the task: decide by hand", len(hostIdx), len(all))
		return
	}
	file, line, ok := splitPlace(t.Path)
	if !ok {
		f.NotPatched = "the task's place is not known"
		return
	}
	if !c.inProject(file) {
		f.NotPatched = notInProject
		return
	}
	src, err := c.readFile(file)
	if err != nil {
		f.NotPatched = "the task's file could not be read"
		return
	}
	root, err := parseYAML(src)
	if err != nil {
		f.NotPatched = "the task's file does not parse"
		return
	}
	tpath, task := taskNode(root, line)
	if task == nil {
		f.NotPatched = fmt.Sprintf("no task starts at %s:%d", c.rel(file), line)
		return
	}
	_, ident, _ := strings.Cut(f.ID, "/")
	key, args := moduleArgs(task, t.Action)
	argName := "name"
	for _, k := range []string{"dest", "path", "name"} {
		if n := mapValue(args, k); n != nil {
			argName = k
			break
		}
	}
	arg := mapValue(args, argName)
	removeTask := func() {
		c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editDelete, Path: tpath})
		f.Edits = append(f.Edits, fmt.Sprintf("remove the task %s:%d (missing on every checked host)", c.rel(file), line))
	}
	switch {
	case arg == nil:
		f.NotPatched = "the task names its object in a way codify does not read"
	case arg.Kind == yaml.ScalarNode && arg.Value == ident:
		removeTask()
	case arg.Kind == yaml.SequenceNode:
		i := seqIndex(arg, ident)
		switch {
		case i < 0:
			f.NotPatched = "the object is not an item of the task's list"
		case len(arg.Content) == 1:
			removeTask()
		default:
			c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editDelete, Path: append(slices.Clone(tpath), key, argName, i)})
			f.Edits = append(f.Edits, fmt.Sprintf("remove %s from the list at %s:%d (missing on every checked host)", ident, c.rel(file), arg.Content[i].Line))
		}
	case arg.Kind == yaml.ScalarNode && strings.HasPrefix(strings.TrimSpace(arg.Value), "{{") && strings.Contains(arg.Value, "item"):
		loop := mapValue(task, "loop")
		if loop == nil {
			loop = mapValue(task, "with_items")
		}
		i := -1
		if loop != nil && loop.Kind == yaml.SequenceNode {
			i = seqIndex(loop, ident)
		}
		switch {
		case i < 0:
			f.NotPatched = "the object is not a plain item of the task's loop"
		case len(loop.Content) == 1:
			removeTask()
		default:
			lk := "loop"
			if mapValue(task, "loop") == nil {
				lk = "with_items"
			}
			c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editDelete, Path: append(slices.Clone(tpath), lk, i)})
			f.Edits = append(f.Edits, fmt.Sprintf("remove %s from the loop at %s:%d (missing on every checked host)", ident, c.rel(file), loop.Content[i].Line))
		}
	default:
		f.NotPatched = "the task names its object with a variable or an expression: change it by hand"
	}
}

func seqIndex(seq *yaml.Node, v string) int {
	for i, it := range seq.Content {
		if it.Kind == yaml.ScalarNode && it.Value == v {
			return i
		}
	}
	return -1
}

// forgottenItem is a forgotten object codify writes as a task.
type forgottenItem struct {
	kind    string
	id      string
	finding int
	owner   string
	group   string
	mode    string
	data    []byte
	secret  bool
	// vaulted is the content encrypted with Vault, with --with-secrets.
	vaulted string
}

// forgottenItem reads what a task needs to write a forgotten object, or
// says why it is not patched.
func (c *codifier) forgottenItem(f *Finding, hostIdx []int) (forgottenItem, string) {
	kind, ident, _ := strings.Cut(f.ID, "/")
	if len(hostIdx) != len(c.hosts) {
		return forgottenItem{}, fmt.Sprintf("on %d of the %d checked hosts only: add it by hand where it belongs", len(hostIdx), len(c.hosts))
	}
	it := forgottenItem{kind: kind, id: ident}
	switch kind {
	case "Package":
		return it, ""
	case "File":
		h0 := &c.hosts[hostIdx[0]]
		o := object(h0, f.ID)
		if o == nil || statusString(o, "type") != "file" {
			return it, "codify writes forgotten regular files only"
		}
		it.owner, it.group, it.mode = statusString(o, "owner"), statusString(o, "group"), statusString(o, "mode")
		fc := h0.Contents[ident]
		for _, i := range hostIdx[1:] {
			if !bytes.Equal(c.hosts[i].Contents[ident].Data, fc.Data) {
				return it, "the content differs between the hosts: add it by hand"
			}
		}
		switch {
		case fc.Data != nil:
			it.data = fc.Data
		case v1alpha1.ContentHidden(fc.Reason) || files.HoldsSecrets(ident) || files.SecretName(ident) != "" || fc.SecretRule != "":
			it.secret = true
			if v, why := c.vaulted(hostIdx, ident); why != "" {
				return it, why
			} else if v != "" {
				it.vaulted = v
			}
		default:
			return it, "the content is not shown (" + notShownWhy(fc) + "): add it by hand"
		}
		return it, ""
	}
	return it, ""
}

// claimsByFile returns, for each tasks file of the project, the claims
// of its tasks, to find the role that already manages the same thing.
func (c *codifier) claimsByFile() map[string][]Claim {
	out := map[string][]Claim{}
	for _, h := range c.hosts {
		for _, t := range h.Tasks {
			file, _, ok := splitPlace(t.Path)
			if !ok || !c.inProject(file) || roleDir(file) == "" {
				continue
			}
			claims, _ := Claims(t)
			out[file] = append(out[file], claims...)
		}
	}
	return out
}

// placeForgotten adds the forgotten packages and files to the role that
// manages the same kind of thing, else to a new role by function.
func (c *codifier) placeForgotten(plan *CodifyPlan, items map[string][]forgottenItem) {
	byFile := c.claimsByFile()
	fileNames := make([]string, 0, len(byFile))
	for f := range byFile {
		fileNames = append(fileNames, f)
	}
	sort.Strings(fileNames)
	var others []forgottenItem
	for k, its := range items {
		if k != "Package" && k != "File" {
			others = append(others, its...)
		}
	}
	sort.Slice(others, func(i, j int) bool { return others[i].finding < others[j].finding })
	c.exportForgotten(plan, others, byFile, fileNames)
	// Packages: the tasks file that installs packages.
	if pk := items["Package"]; len(pk) > 0 {
		target := ""
		for _, f := range fileNames {
			for _, cl := range byFile[f] {
				if cl.Kind == "Package" && !cl.Absent {
					target = f
					break
				}
			}
			if target != "" {
				break
			}
		}
		why := "(the role that installs packages)"
		if target == "" {
			target, why = c.newRoleIfAllowed(rolePackages)
		}
		var names []any
		if why := c.blockedAt(target); why != "" {
			for _, it := range pk {
				plan.Findings[it.finding].NotPatched = why
			}
			pk = nil
		}
		for _, it := range pk {
			names = append(names, it.id)
			plan.Findings[it.finding].Edits = append(plan.Findings[it.finding].Edits,
				fmt.Sprintf("add to %s %s", c.rel(target), why))
		}
		if len(names) > 0 {
			c.appends[target] = append(c.appends[target], yamlText([]any{omap{
				{"name", "Install the packages kept on the server"},
				{"ansible.builtin.package", omap{{"name", names}, {"state", "present"}}},
			}}))
		}
	}
	for _, it := range items["File"] {
		target, why := c.fileRole(it.id, byFile, fileNames)
		if target == "" {
			target, why = c.newRoleIfAllowed(roleFiles)
		}
		f := &plan.Findings[it.finding]
		if b := c.blockedAt(target); b != "" {
			f.NotPatched = b
			continue
		}
		role := roleDir(target)
		args := omap{}
		if it.vaulted != "" {
			v := slug(roleNameOf(role)) + "_content_" + slug(it.id)
			c.appendDefaultNode(role, v, node(vaultValue(it.vaulted)))
			args = append(args, kv{"content", "{{ " + v + " }}"})
			f.Notes = append(f.Notes, fmt.Sprintf("the content may hold secrets: %s holds it encrypted with Ansible Vault", v))
		} else if it.secret {
			v := slug(roleNameOf(role)) + "_content_" + slug(it.id)
			c.appendDefault(role, v, "{{ undef(hint='"+contentHint(it.id, "Lemano does not show it, as it may hold secrets")+"') }}")
			args = append(args, kv{"content", "{{ " + v + " }}"})
			f.Notes = append(f.Notes, fmt.Sprintf("the content may hold secrets: set %s yourself (it is left undefined in %s)", v, c.rel(filepath.Join(role, "defaults", "main.yml"))))
		} else {
			name := filepath.Base(it.id)
			dst := filepath.Join(role, "files", name)
			if _, err := os.Stat(dst); err == nil || c.created[dst] != nil {
				name = slug(it.id)
				dst = filepath.Join(role, "files", name)
			}
			c.created[dst] = it.data
			args = append(args, kv{"src", name})
			f.Edits = append(f.Edits, c.rel(dst)+" (the server's file)")
		}
		args = append(args, kv{"dest", it.id}, kv{"owner", it.owner}, kv{"group", it.group}, kv{"mode", it.mode})
		c.appends[target] = append(c.appends[target], yamlText([]any{omap{
			{"name", "Write " + it.id},
			{"ansible.builtin.copy", args},
		}}))
		f.Edits = append(f.Edits, fmt.Sprintf("add to %s %s", c.rel(target), why))
	}
}

func roleNameOf(role string) string { return filepath.Base(role) }

// fileRole returns the tasks file of the role that manages files in the
// same folder as p, or a service named after that folder.
func (c *codifier) fileRole(p string, byFile map[string][]Claim, names []string) (string, string) {
	best, depth := "", 0
	dir := filepath.ToSlash(filepath.Dir(p))
	for _, f := range names {
		for _, cl := range byFile[f] {
			var d int
			switch {
			case cl.Kind == "File" && cl.ID != "":
				d = commonDepth(dir, filepath.ToSlash(filepath.Dir(cl.ID)))
			case cl.Kind == "Service":
				if seg := strings.Split(strings.TrimPrefix(dir, "/etc/"), "/")[0]; seg != "" && strings.HasPrefix(cl.ID, seg) {
					d = 2
				}
			}
			if d >= 2 && d > depth {
				best, depth = f, d
			}
		}
	}
	if best == "" {
		return "", ""
	}
	return best, fmt.Sprintf("(the role that manages %s)", dir)
}

// commonDepth counts the folders two paths share: /etc/ssh and
// /etc/ssh/sshd_config.d share 2.
func commonDepth(a, b string) int {
	x, y := strings.Split(strings.Trim(a, "/"), "/"), strings.Split(strings.Trim(b, "/"), "/")
	n := 0
	for n < len(x) && n < len(y) && x[n] == y[n] {
		n++
	}
	return n
}

// blockedNoPlay marks a new role that no play can take: every play that
// lists roles runs on hosts outside the check.
const blockedNoPlay = "\x00blocked"

// newRoleIfAllowed returns the tasks file of a new role, or blockedNoPlay
// with the hosts that keep every play from taking it.
func (c *codifier) newRoleIfAllowed(name string) (string, string) {
	if _, others := c.rolePlay(); others != nil {
		return blockedNoPlay, protected(others)
	}
	file := c.newRole(name)
	if !c.isNewTasksFile(file) {
		return file, "(the role " + name + ")"
	}
	return file, "(a new role)"
}

// blockedAt says why nothing may be added to a tasks file: the plays that
// run it also run on hosts outside the check; "" when it may.
func (c *codifier) blockedAt(target string) string {
	if target == blockedNoPlay {
		_, others := c.rolePlay()
		return "every play of the playbook that lists roles is " + protected(others) + "; add it by hand where it belongs"
	}
	if c.isNewTasksFile(target) {
		return ""
	}
	if o := c.others(target); len(o) > 0 {
		return "the role " + roleNameOf(roleDir(target)) + " is " + protected(o) + "; check every host of its plays to add it there"
	}
	return ""
}

// rolePlay returns the index of the first play of the first playbook that
// lists roles and whose hosts were all checked; with none, the hosts
// outside the check of those plays. Without play information, the first
// play that lists roles.
func (c *codifier) rolePlay() (int, []string) {
	b, err := c.readFile(c.opts.Playbooks[0])
	if err != nil {
		return 0, nil
	}
	root, err := parseYAML(b)
	if err != nil || root.Kind != yaml.SequenceNode {
		return 0, nil
	}
	var others []string
	first := -1
	// The plays the scan lists follow the playbook with each imported
	// playbook's plays in its place: pi is this play's place there.
	pi := -1
	unknown := false
	for i, play := range root.Content {
		if imp := importedPlaybook(play); imp != "" {
			n, ok := c.playCount(filepath.Join(filepath.Dir(c.opts.Playbooks[0]), imp), 0)
			if !ok {
				// The plays after it cannot be matched to the scan's:
				// each of them counts as running on every host of them.
				unknown = true
			}
			pi += n
			continue
		}
		pi++
		roles := mapValue(play, "roles")
		if roles == nil || roles.Kind != yaml.SequenceNode || len(roles.Content) == 0 {
			continue
		}
		if first < 0 {
			first = i
		}
		if len(c.opts.Plays) == 0 {
			return i, nil
		}
		var out []string
		if unknown {
			out = c.uncheckedHosts()
		} else if pi < len(c.opts.Plays) {
			for _, h := range c.opts.Plays[pi].Hosts {
				if !slices.ContainsFunc(c.hosts, func(ch CodifyHost) bool { return ch.Host == h }) {
					out = append(out, h)
				}
			}
		}
		if len(out) == 0 {
			return i, nil
		}
		for _, h := range out {
			if !slices.Contains(others, h) {
				others = append(others, h)
			}
		}
	}
	if first < 0 {
		return 0, nil
	}
	return 0, others
}

// importedPlaybook returns the playbook a playbook entry imports, or ""
// when the entry is a play.
func importedPlaybook(entry *yaml.Node) string {
	for _, k := range []string{"import_playbook", "ansible.builtin.import_playbook", "ansible.legacy.import_playbook"} {
		if v := mapValue(entry, k); v != nil {
			if v.Kind == yaml.ScalarNode && v.Value != "" {
				return v.Value
			}
			return "\x00" // a form that cannot be followed
		}
	}
	return ""
}

// playCount returns how many plays the playbook at p holds, its imported
// playbooks' included; false when one cannot be read before the run (a
// templated name, a collection's playbook).
func (c *codifier) playCount(p string, depth int) (int, bool) {
	if depth > 20 || strings.Contains(p, "\x00") || strings.Contains(p, "{{") || strings.Contains(p, "{%") {
		return 0, false
	}
	b, err := c.readFile(p)
	if err != nil {
		return 0, false
	}
	root, err := parseYAML(b)
	if err != nil || root.Kind != yaml.SequenceNode {
		return 0, false
	}
	n := 0
	for _, entry := range root.Content {
		imp := importedPlaybook(entry)
		if imp == "" {
			n++
			continue
		}
		m, ok := c.playCount(filepath.Join(filepath.Dir(p), imp), depth+1)
		if !ok {
			return 0, false
		}
		n += m
	}
	return n, true
}

// uncheckedHosts returns every host of the scan's plays that the check
// did not read.
func (c *codifier) uncheckedHosts() []string {
	var out []string
	for _, p := range c.opts.Plays {
		for _, h := range p.Hosts {
			if !slices.Contains(out, h) && !slices.ContainsFunc(c.hosts, func(ch CodifyHost) bool { return ch.Host == h }) {
				out = append(out, h)
			}
		}
	}
	return out
}

// newRole returns the tasks file of a new role, added to the first
// playbook.
func (c *codifier) newRole(name string) string {
	file := filepath.Join(c.opts.Root, "roles", name, "tasks", "main.yml")
	if slices.Contains(c.newRoles, name) {
		return file
	}
	if _, err := os.Stat(file); err == nil {
		return file
	}
	c.newRoles = append(c.newRoles, name)
	c.created[file] = []byte("---\n# " + roleDescription(name) + ", kept from the servers.\n")
	return file
}

// appendDefault adds a value to a role's defaults.
func (c *codifier) appendDefault(role, k, v string) {
	file := filepath.Join(role, "defaults", "main.yml")
	text := yamlText(omap{{k, v}})
	if b, err := c.readFile(file); err == nil {
		if root, err := parseYAML(b); err == nil && root.Kind == yaml.MappingNode && len(root.Content) > 0 && root.Style&yaml.FlowStyle == 0 {
			c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editAppend, Text: text})
			return
		}
		if len(bytes.TrimSpace(b)) > 0 && string(bytes.TrimSpace(b)) != "---" {
			return
		}
	}
	c.created[file] = append([]byte("---\n"), text...)
}

// yamlText writes v as YAML text, without a document start.
func yamlText(v any) string {
	return strings.TrimPrefix(string(yamlDoc("", v)), "---\n")
}

// render turns the planned edits into the new content of each file.
func (c *codifier) render(plan *CodifyPlan) error {
	// Values per host go to host_vars.
	hostNames := make([]string, 0, len(c.hostVars))
	for h := range c.hostVars {
		hostNames = append(hostNames, h)
	}
	sort.Strings(hostNames)
	for _, h := range hostNames {
		file := filepath.Join(c.opts.Root, "host_vars", h+".yml")
		if _, err := os.Stat(file); err != nil {
			if alt := filepath.Join(c.opts.Root, "host_vars", h+".yaml"); fileExists(alt) {
				file = alt
			}
		}
		var root *yaml.Node
		if b, err := c.readFile(file); err == nil {
			root, _ = parseYAML(b)
		}
		var add omap
		seen := map[string]bool{}
		for _, e := range c.hostVars[h] {
			if seen[e.K] {
				continue
			}
			seen[e.K] = true
			if root != nil && root.Kind == yaml.MappingNode && mapValue(root, e.K) != nil {
				if s, ok := scalarText(e.V); ok {
					c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editReplace, Path: []any{e.K}, Value: s})
				} else {
					return fmt.Errorf("%s already sets %s: change it by hand", c.rel(file), e.K)
				}
				continue
			}
			add = append(add, e)
		}
		if len(add) == 0 {
			continue
		}
		switch {
		case root != nil && root.Kind == yaml.MappingNode && len(root.Content) > 0 && root.Style&yaml.FlowStyle == 0:
			c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editAppend, Text: yamlText(add)})
		case root == nil && !fileExists(file):
			c.created[file] = []byte("---\n# Values of " + h + " that differ from the other hosts.\n" + yamlText(add))
		default:
			return fmt.Errorf("%s holds no YAML mapping codify can add to", c.rel(file))
		}
	}
	// New roles go into the first play of the first playbook.
	for _, r := range c.newRoles {
		if err := c.addRoleToPlaybook(r); err != nil {
			return err
		}
	}
	for file, tasks := range c.appends {
		sep := ""
		if b, err := c.readFile(file); err == nil && bytes.Contains(b, []byte("\n\n-")) {
			sep = "\n" // the file sets its tasks apart with blank lines
		}
		var text strings.Builder
		for _, t := range tasks {
			text.WriteString(sep + t)
		}
		c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editAppend, Text: text.String()})
	}
	paths := map[string]bool{}
	for p := range c.yamlEdits {
		paths[p] = true
	}
	for p := range c.lineEdits {
		paths[p] = true
	}
	for p := range c.created {
		paths[p] = true
	}
	for p := range paths {
		old, err := os.ReadFile(p) //nolint:gosec // a file of the user's own project
		if err != nil {
			old = nil
		}
		cur := old
		if b, ok := c.created[p]; ok {
			cur = b
		}
		if le := c.lineEdits[p]; le != nil {
			cur = applyLineEdits(cur, le)
		}
		if ed := c.yamlEdits[p]; len(ed) > 0 {
			if old == nil && c.isNewTasksFile(p) {
				// A new tasks file: its tasks are its whole list.
				var b strings.Builder
				b.Write(cur)
				for _, e := range ed {
					b.WriteString(e.Text)
				}
				cur = []byte(b.String())
			} else {
				out, err := applyYAMLEdits(cur, ed)
				if err != nil {
					return fmt.Errorf("%s: %w", c.rel(p), err)
				}
				cur = out
			}
		}
		if bytes.Equal(old, cur) && old != nil {
			continue
		}
		plan.Files[c.rel(p)] = FileEdit{Old: old, New: cur}
	}
	return nil
}

// isNewTasksFile reports whether p is the tasks file of a new role.
func (c *codifier) isNewTasksFile(p string) bool {
	for _, r := range c.newRoles {
		if p == filepath.Join(c.opts.Root, "roles", r, "tasks", "main.yml") {
			return true
		}
	}
	return false
}

// scalarText returns a plain value as text.
func scalarText(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case int64, float64, bool:
		return fmt.Sprint(x), true
	}
	return "", false
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func applyLineEdits(b []byte, edits map[int]lineEdit) []byte {
	lines := splitText(b)
	var out []string
	for i, l := range lines {
		e, ok := edits[i]
		if !ok {
			out = append(out, l)
			continue
		}
		out = append(out, e.lines...)
	}
	s := strings.Join(out, "\n")
	if len(out) > 0 {
		s += "\n"
	}
	return []byte(s)
}

// addRoleToPlaybook adds a role to the first play of the first playbook
// that lists roles, else to the first play.
func (c *codifier) addRoleToPlaybook(role string) error {
	pb := c.opts.Playbooks[0]
	b, err := c.readFile(pb)
	if err != nil {
		return err
	}
	root, err := parseYAML(b)
	if err != nil || root.Kind != yaml.SequenceNode || len(root.Content) == 0 {
		return fmt.Errorf("%s: not a list of plays", c.rel(pb))
	}
	if i, others := c.rolePlay(); others == nil {
		if roles := mapValue(root.Content[i], "roles"); roles != nil && roles.Kind == yaml.SequenceNode && len(roles.Content) > 0 {
			// In the list's own style: a plain name, or a mapping.
			entry := yamlText([]any{omap{{"role", role}}})
			if roles.Content[0].Kind == yaml.ScalarNode {
				entry = yamlText([]any{role})
			}
			c.yamlEdits[pb] = append(c.yamlEdits[pb], yamlEdit{Kind: editAppend, Path: []any{i, "roles"}, Text: entry})
			return nil
		}
	}
	c.yamlEdits[pb] = append(c.yamlEdits[pb], yamlEdit{Kind: editAppend, Path: []any{0}, Text: yamlText(omap{{"roles", []any{omap{{"role", role}}}}})})
	return nil
}

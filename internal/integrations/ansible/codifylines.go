// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/opafra/lemano/api/v1alpha1"
)

// A file that a role edits line by line (lineinfile, blockinfile) is
// managed in part: the role claims its lines and no others. When the
// managed line or block changed on the server, codify sets the task's
// line or block to what the server holds, where the task or its variable
// defines it. What it cannot decide it lists, with the reason.

// The markers of a blockinfile task when it names none.
const (
	defaultBlockMarker = "# {mark} ANSIBLE MANAGED BLOCK"
	defaultMarkBegin   = "BEGIN"
	defaultMarkEnd     = "END"
)

// hiddenLines is why the lines of a file whose content is not shown are
// not written.
const hiddenLines = "the file may hold secrets: change it by hand"

// lineTasks returns, on the first host, the lineinfile and blockinfile
// tasks that changed and manage the file at p, one per place.
func (c *codifier) lineTasks(h *CodifyHost, p string) []*TaskResult {
	var out []*TaskResult
	seen := map[string]bool{}
	for i := range h.Tasks {
		t := &h.Tasks[i]
		short, _ := shortModule(t.Action)
		if !t.Changed || t.Failed || t.Skipped || short != "lineinfile" && short != "blockinfile" {
			continue
		}
		claims, _ := Claims(*t)
		if !slices.ContainsFunc(claims, func(cl Claim) bool { return cl.Kind == "File" && cl.ID == p }) {
			continue
		}
		if k := t.Path + "\x00" + t.Name; !seen[k] {
			seen[k] = true
			out = append(out, t)
		}
	}
	return out
}

// hostTask returns the result of the task t on a host: the one at the
// same place with the same name.
func hostTask(h *CodifyHost, t *TaskResult) *TaskResult {
	for i := range h.Tasks {
		if h.Tasks[i].Path == t.Path && h.Tasks[i].Name == t.Name {
			return &h.Tasks[i]
		}
	}
	return nil
}

// taskArg returns the value of an argument of a task: the resolved one the
// plugin kept, else the literal the task's file writes. known is false
// when the task writes it as an expression the plugin did not resolve; an
// argument the task does not write is "" and known.
func (c *codifier) taskArg(t *TaskResult, name string) (value string, known bool) {
	if v, ok := t.Args[name]; ok {
		return v, true
	}
	file, line, ok := splitPlace(t.Path)
	if !ok {
		return "", false
	}
	src, err := c.readFile(file)
	if err != nil {
		return "", false
	}
	root, err := parseYAML(src)
	if err != nil {
		return "", false
	}
	_, task := taskNode(root, line)
	if task == nil {
		return "", false
	}
	_, args := moduleArgs(task, t.Action)
	n := mapValue(args, name)
	switch {
	case n == nil && args != nil && args.Kind == yaml.MappingNode:
		return "", true
	case n == nil || n.Kind != yaml.ScalarNode || isTemplated(n.Value):
		return "", false
	}
	return n.Value, true
}

// serverLine returns the line of a file that a lineinfile task manages: the
// one its regexp matches, else the line it writes. The second result says
// why the line cannot be told.
func serverLine(lines []string, regexpArg, line string) (string, string) {
	var found []string
	switch {
	case regexpArg != "":
		re, err := regexp.Compile(regexpArg)
		if err != nil {
			return "", "the task's regexp is not one codify can evaluate"
		}
		for _, l := range lines {
			if re.MatchString(l) {
				found = append(found, l)
			}
		}
	case line != "":
		for _, l := range lines {
			if l == line {
				found = append(found, l)
			}
		}
	default:
		return "", "the task names neither a line nor a regexp"
	}
	switch len(found) {
	case 0:
		if regexpArg != "" {
			return "", "no line of the file matches the task's regexp any more: restore the line, or change the regexp and the line by hand"
		}
		return "", "the task's line is not in the file: restore it or remove the task by hand"
	case 1:
		return found[0], ""
	}
	return "", fmt.Sprintf("%d lines of the file match: decide which one the task manages by hand", len(found))
}

// serverBlock returns the lines between the markers of a blockinfile
// task, as a text without its final line break.
func serverBlock(lines []string, begin, end string) (string, string) {
	var b, e []int
	for i, l := range lines {
		switch l {
		case begin:
			b = append(b, i)
		case end:
			e = append(e, i)
		}
	}
	if len(b) != 1 || len(e) != 1 || b[0] >= e[0] {
		return "", "the file does not hold the block's markers exactly once each: change it by hand"
	}
	if e[0] == b[0]+1 {
		return "", "the block is empty on the server (an empty block removes it): change it by hand"
	}
	return strings.Join(lines[b[0]+1:e[0]], "\n"), ""
}

// blockMarkers returns the two marker lines of a blockinfile task.
func (c *codifier) blockMarkers(t *TaskResult) (begin, end string, known bool) {
	marker, k1 := c.taskArg(t, "marker")
	mb, k2 := c.taskArg(t, "marker_begin")
	me, k3 := c.taskArg(t, "marker_end")
	if !k1 || !k2 || !k3 {
		return "", "", false
	}
	if marker == "" {
		marker = defaultBlockMarker
	}
	if mb == "" {
		mb = defaultMarkBegin
	}
	if me == "" {
		me = defaultMarkEnd
	}
	return strings.ReplaceAll(marker, "{mark}", mb), strings.ReplaceAll(marker, "{mark}", me), true
}

// driftedLines plans the edits of the lineinfile and blockinfile tasks
// that manage a drifted file.
func (c *codifier) driftedLines(f *Finding, hostIdx []int, p string) (bool, string) {
	tasks := c.lineTasks(&c.hosts[hostIdx[0]], p)
	if len(tasks) == 0 {
		return false, ""
	}
	edited := false
	var whys []string
	for _, t := range tasks {
		done, why := c.lineTask(f, hostIdx, t, p)
		edited = edited || done
		if why != "" {
			whys = append(whys, fmt.Sprintf("%s (%s): %s", t.Name, c.placeText(t), why))
		}
	}
	return edited, strings.Join(whys, "; ")
}

// placeText names a task's place relative to the project.
func (c *codifier) placeText(t *TaskResult) string {
	if file, line, ok := splitPlace(t.Path); ok {
		return fmt.Sprintf("%s:%d", c.rel(file), line)
	}
	return t.Path
}

// lineTask plans the edit of one task.
func (c *codifier) lineTask(f *Finding, hostIdx []int, t *TaskResult, p string) (bool, string) {
	short, _ := shortModule(t.Action)
	file, _, ok := splitPlace(t.Path)
	if !ok {
		return false, "the task's place is not known"
	}
	if !c.inProject(file) {
		return false, notInProject
	}
	if t.Args["state"] == "absent" && short == "blockinfile" {
		return false, "the task removes the block and the server holds it: decide by hand"
	}
	arg := "line"
	if short == "blockinfile" {
		arg = "block"
	}
	// Whether the content is shown decides everything that follows.
	hidden := false
	for _, i := range hostIdx {
		fc, ok := c.hosts[i].Contents[p]
		switch {
		case !ok:
			return false, "the content of the file was not stored"
		case fc.Data == nil && v1alpha1.ContentHidden(fc.Reason):
			hidden = true
		case fc.Data == nil:
			return false, "the content of the file is not shown (" + notShownWhy(fc) + ")"
		}
	}
	if hidden && c.opts.Vault == nil {
		return false, hiddenLines
	}
	// What the server holds, per host that ran the task and changed.
	values := map[string]string{}
	var plain []byte
	for _, i := range hostIdx {
		h := &c.hosts[i]
		ht := hostTask(h, t)
		if ht == nil || !ht.Changed {
			continue
		}
		data := h.Contents[p].Data
		if hidden {
			data = h.Secrets[p].Data
			if data == nil {
				return false, hiddenLines
			}
		}
		v, why := c.serverValue(ht, short, splitText(data))
		if why != "" {
			if hidden {
				return false, hiddenLines
			}
			return false, why
		}
		if hidden && plain != nil && !bytes.Equal(plain, []byte(v)) {
			return false, "the value differs between the hosts: change it by hand"
		}
		plain = []byte(v)
		values[h.Host] = v
	}
	if len(values) == 0 {
		return false, ""
	}
	if hidden {
		return c.vaultLine(f, t, arg, plain, values)
	}
	// A value the task already writes is nothing to change.
	same := true
	for _, i := range hostIdx {
		h := &c.hosts[i]
		if v, ok := values[h.Host]; ok {
			cur, _ := c.taskArg(hostTask(h, t), arg)
			same = same && equalLines(cur, v)
		}
	}
	if same {
		return false, ""
	}
	for _, i := range hostIdx {
		if v, ok := values[c.hosts[i].Host]; ok {
			old, _ := c.taskArg(hostTask(&c.hosts[i], t), arg)
			f.Changes = append(f.Changes, fmt.Sprintf("%s: %s -> %s", arg, previewText(old), previewText(v)))
			break
		}
	}
	if short == "lineinfile" && t.Args["state"] == "absent" {
		return c.absentToPresent(f, t, values)
	}
	return c.setArg(f, t, arg, values)
}

// equalLines compares two texts line by line, without their final line
// break.
func equalLines(a, b string) bool {
	return strings.TrimRight(a, "\n") == strings.TrimRight(b, "\n")
}

// oneLine shortens a text for a preview.
func previewText(s string) string {
	s = strings.TrimRight(s, "\n")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " ... (" + fmt.Sprint(strings.Count(s, "\n")+1) + " lines)"
	}
	return s
}

// serverValue returns what the server holds of a task's managed part.
func (c *codifier) serverValue(t *TaskResult, short string, lines []string) (string, string) {
	if short == "blockinfile" {
		begin, end, known := c.blockMarkers(t)
		if !known {
			return "", "the task's markers are expressions codify cannot resolve: change it by hand"
		}
		return serverBlock(lines, begin, end)
	}
	if bf, known := c.taskArg(t, "backrefs"); !known || isTrue(bf) {
		return "", "the task uses backrefs, so its line is a pattern: change it by hand"
	}
	re, k1 := c.taskArg(t, "regexp")
	line, k2 := c.taskArg(t, "line")
	if !k1 {
		return "", "the task's regexp is an expression codify cannot resolve: change it by hand"
	}
	if !k2 && t.Args["state"] != "absent" {
		line = ""
	}
	if t.Args["state"] == "absent" && re == "" && line == "" {
		return "", "the task names neither a line nor a regexp"
	}
	return serverLine(lines, re, line)
}

// mark records the planned edits, to take back what an edit that cannot
// be made would leave.
type editMark struct {
	files map[string]int
	hv    map[string]int
}

func (c *codifier) mark() editMark {
	m := editMark{files: map[string]int{}, hv: map[string]int{}}
	for k, v := range c.yamlEdits {
		m.files[k] = len(v)
	}
	for k, v := range c.hostVars {
		m.hv[k] = len(v)
	}
	return m
}

// settle checks that the edits planned since m can be made. When they
// cannot, or when they went to host_vars and the caller does not allow it,
// they are taken back and the reason is returned.
func (c *codifier) settle(m editMark, allowHostVars bool) string {
	var why string
	for k, v := range c.hostVars {
		if len(v) > m.hv[k] && !allowHostVars {
			why = "the value is shared or differs between the hosts: change it by hand"
		}
	}
	if why == "" {
		for k, v := range c.yamlEdits {
			if len(v) <= m.files[k] {
				continue
			}
			src, err := c.readFile(k)
			if err != nil {
				why = "a file could not be read"
				break
			}
			if _, err := applyYAMLEdits(src, v); err != nil {
				why = fmt.Sprintf("%s cannot be edited in place (%v): change it by hand", c.rel(k), err)
				break
			}
		}
	}
	if why != "" {
		for k := range c.yamlEdits {
			c.yamlEdits[k] = c.yamlEdits[k][:m.files[k]]
		}
		for k := range c.hostVars {
			c.hostVars[k] = c.hostVars[k][:m.hv[k]]
		}
	}
	return why
}

// setArg sets an argument of a task to the server's values, where it is
// defined.
func (c *codifier) setArg(f *Finding, t *TaskResult, arg string, values map[string]string) (bool, string) {
	m := c.mark()
	where, note, why := c.editArg(t, argEdit{arg: arg, values: values})
	if why != "" {
		return false, why
	}
	// A block spans lines: it goes where one value serves every host.
	if why := c.settle(m, arg == "line"); why != "" {
		return false, why
	}
	f.Edits = append(f.Edits, where)
	if note != "" {
		f.Notes = append(f.Notes, note)
	}
	return true, ""
}

// absentToPresent plans, for a lineinfile task that removes a line the
// server holds, the task that keeps it: state present, with the server's
// line. Removing the task is offered as the alternative.
func (c *codifier) absentToPresent(f *Finding, t *TaskResult, values map[string]string) (bool, string) {
	file, line, _ := splitPlace(t.Path)
	src, err := c.readFile(file)
	if err != nil {
		return false, "the task's file could not be read"
	}
	root, err := parseYAML(src)
	if err != nil {
		return false, "the task's file does not parse"
	}
	tpath, task := taskNode(root, line)
	if task == nil {
		return false, fmt.Sprintf("no task starts at %s:%d", c.rel(file), line)
	}
	key, args := moduleArgs(task, t.Action)
	if args == nil || args.Kind != yaml.MappingNode {
		return false, "the task does not write its arguments as a YAML mapping"
	}
	m, edits := c.mark(), len(f.Edits)
	fail := func(why string) (bool, string) {
		c.rollbackAll(m)
		f.Edits = f.Edits[:edits]
		return false, why
	}
	state := map[string]string{}
	for h := range values {
		state[h] = "present"
	}
	where, _, why := c.editArg(t, argEdit{arg: "state", values: state})
	if why != "" {
		return fail(why)
	}
	f.Edits = append(f.Edits, where)
	if mapValue(args, "line") != nil {
		w2, _, why := c.editArg(t, argEdit{arg: "line", values: values})
		if why != "" {
			return fail(why)
		}
		f.Edits = append(f.Edits, w2)
	} else {
		if !c.uniform(t, values) {
			return fail("the hosts hold different lines, or the task is shared: change it by hand")
		}
		c.yamlEdits[file] = append(c.yamlEdits[file], yamlEdit{Kind: editAppend, Path: append(slices.Clone(tpath), key), Text: yamlText(omap{{"line", firstValue(values)}})})
		f.Edits = append(f.Edits, fmt.Sprintf("%s:%d line: added, with the line the server holds", c.rel(file), line))
	}
	if why := c.settle(m, false); why != "" {
		return fail(why)
	}
	f.Notes = append(f.Notes, fmt.Sprintf("the task removes a line the server holds: codify keeps it (state: present); "+
		"to remove the line instead, restore the file by hand, or remove the task at %s", c.placeText(t)))
	return true, ""
}

// rollbackAll takes back every edit planned since m.
func (c *codifier) rollbackAll(m editMark) {
	for k := range c.yamlEdits {
		c.yamlEdits[k] = c.yamlEdits[k][:m.files[k]]
	}
	for k := range c.hostVars {
		c.hostVars[k] = c.hostVars[k][:m.hv[k]]
	}
}

// vaultLine writes the value of a file that may hold secrets as an
// Ansible Vault value, where the task or its variable defines it: never
// in plain text, and only with --with-secrets.
func (c *codifier) vaultLine(f *Finding, t *TaskResult, arg string, plain []byte, values map[string]string) (bool, string) {
	if t.Args["state"] == "absent" {
		return false, hiddenLines
	}
	enc, err := c.opts.Vault(plain)
	if err != nil {
		return false, "could not encrypt the value: " + err.Error()
	}
	same := map[string]string{}
	for h := range values {
		same[h] = enc
	}
	m := c.mark()
	c.editKind = editVault
	where, _, why := c.editArg(t, argEdit{arg: arg, values: same})
	c.editKind = editReplace
	if why != "" {
		return false, why
	}
	if why := c.settle(m, false); why != "" {
		return false, why
	}
	f.Changes = append(f.Changes, arg+": changed (value not shown)")
	f.Edits = append(f.Edits, where+", encrypted with Ansible Vault")
	return true, ""
}

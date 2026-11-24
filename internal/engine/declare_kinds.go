// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/kinds"
	"github.com/opafra/lemano/internal/store"
)

// A declarer turns what a pass observed of one object into the fields of
// its kind that a declaration sets. It returns only fields of the kind's
// spec: what is only observed (hashes, times, counters, the order of
// units) has no place in it. A field the declarer cannot give, because the
// record holds only a keyed hash of it or does not hold it, is named in
// the notes, which become comments above the resource. The defaults of
// the kind's schema are removed afterwards, so a declarer may set a field
// to its default.
type declarer func(c *declareContext, id string, st map[string]any) (spec map[string]any, notes []string)

// declareContext is what a declarer may look up.
type declareContext struct {
	kind *kinds.Kind
	// groupNames maps a group number to its name, from the Group objects
	// of the generation being declared.
	groupNames map[int64]string

	// ctx, e and gen reach the store: the kept text of a command, and the
	// File object of the file that holds it.
	ctx context.Context //nolint:containedctx // the context of one Declaration call
	e   *Engine
	gen store.Generation
	// err is the first failure to read the store; Declaration returns it.
	err error
}

// fileStatus returns the status of the File object at path in the
// generation being declared.
func (c *declareContext) fileStatus(path string) (map[string]any, bool) {
	key := objectKey("File", path)
	h, ok := c.gen.Objects[key]
	if !ok {
		return nil, false
	}
	st, err := c.e.objectStatus(c.ctx, key, h)
	if err != nil {
		c.fail(err)
		return nil, false
	}
	return st, true
}

// fail keeps the first failure to read the store.
func (c *declareContext) fail(err error) {
	if c.err == nil {
		c.err = err
	}
}

// readableBy says why the file at src cannot be taken as readable by
// every user, or "" when it can.
func (c *declareContext) readableBy(src string) string {
	if src == "" {
		return "the file that holds it is not recorded"
	}
	fs, ok := c.fileStatus(src)
	switch {
	case !ok:
		return src + " is not recorded, so who can read it is not known"
	case !worldReadable(fs):
		return src + " is not readable by every user"
	}
	return ""
}

// shownText gives the text a record holds only as the keyed hash sealed,
// when it may be written, under the rule of a file's content: the file src
// that holds it is readable by every user, and the text does not look like
// a secret. Otherwise it returns why it is left out, in words.
func (c *declareContext) shownText(src, sealed string) (text, why string) {
	if sealed == "" {
		return "", "the record holds no text"
	}
	if why := c.readableBy(src); why != "" {
		return "", why
	}
	data, err := c.e.store.Kept(c.ctx, sealed)
	if errors.Is(err, store.ErrNotFound) {
		return "", "its text was not kept when this generation was read"
	}
	if err != nil {
		c.fail(err)
		return "", "its text could not be read"
	}
	defer clear(data)
	if r := files.Secret(src, data); r != "" {
		return "", "it looks like it holds a secret: " + r
	}
	return string(data), ""
}

// sensitive reports whether the field at path holds a keyed hash in place
// of its value, by the kind's declaration.
func (c *declareContext) sensitive(path ...string) bool { return c.kind.IsSensitive(path) }

// declarers holds the declarer of each kind. A kind without one declares
// no field.
var declarers = map[string]declarer{
	"Package":          declarePackage,
	"File":             declareFile,
	"Checkout":         declareCheckout,
	"Service":          declareService,
	"User":             declareUser,
	"Group":            declareGroup,
	"SshAuthorizedKey": declareSSHKey,
	"SudoRule":         declareSudoRule,
	"Cron":             declareCron,
	"FirewallRule":     declareFirewallRule,
	"Sysctl":           declareSysctl,
	"Mount":            declareMount,
	"Swap":             declareSwap,
}

func flag(st map[string]any, name string) (value, present bool) {
	v, ok := st[name].(bool)
	return v, ok
}

func intOf(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), n == float64(int64(n))
	}
	return 0, false
}

func strList(v any) []any {
	list, _ := v.([]any)
	out := make([]any, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func setIf(spec map[string]any, name string, v any) {
	switch x := v.(type) {
	case string:
		if x == "" {
			return
		}
	case []any:
		if len(x) == 0 {
			return
		}
	}
	spec[name] = v
}

func declarePackage(_ *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	if state := str(st, "state"); state != "" && state != "installed" {
		// Only the configuration files remain, or the removal stopped
		// half way: the package is not installed.
		spec["ensure"] = "absent"
		return spec, nil
	}
	setIf(spec, "version", str(st, "version"))
	if held, ok := flag(st, "held"); ok {
		spec["hold"] = held
	}
	if manual, ok := flag(st, "manual"); ok {
		spec["manual"] = manual
	}
	return spec, nil
}

func declareFile(_ *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	typ := str(st, files.TypeField)
	if typ == "missing" {
		// A package's file that is gone: the server does not have it.
		spec["ensure"] = "absent"
		return spec, nil
	}
	spec["type"] = typ
	setIf(spec, "owner", str(st, "owner"))
	setIf(spec, "group", str(st, "group"))
	setIf(spec, "mode", str(st, "mode"))
	if typ == "symlink" {
		setIf(spec, "target", str(st, "target"))
	}
	return spec, nil
}

func declareCheckout(_ *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	setIf(spec, "vcs", str(st, "vcs"))
	setIf(spec, "remote", str(st, "remote"))
	setIf(spec, "branch", str(st, "branch"))
	return spec, nil
}

func declareService(_ *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	switch str(st, "activeState") {
	case "active", "activating", "reloading":
		spec["state"] = "running"
	case "":
	default:
		spec["state"] = "stopped"
	}
	file := str(st, "unitFileState")
	switch {
	case strings.HasPrefix(file, "enabled"):
		spec["enabled"] = true
	case file == "disabled":
		spec["enabled"] = false
	}
	if file == "masked" || str(st, "loadState") == "masked" {
		spec["masked"] = true
	}
	return spec, nil
}

func declareUser(c *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	var notes []string
	if uid, ok := intOf(st["uid"]); ok {
		spec["uid"] = uid
	}
	if gid, ok := intOf(st["gid"]); ok {
		if name, found := c.groupNames[gid]; found {
			spec["group"] = name
		} else {
			notes = append(notes, fmt.Sprintf("group not written: no group of the generation has the number %d", gid))
		}
	}
	setIf(spec, "groups", strList(st["groups"]))
	setIf(spec, "shell", str(st, "shell"))
	setIf(spec, "home", str(st, "home"))
	if system, ok := flag(st, "system"); ok {
		spec["system"] = system
	}
	if locked, ok := flag(st, "locked"); ok {
		spec["locked"] = locked
	}
	return spec, notes
}

func declareGroup(_ *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	if gid, ok := intOf(st["gid"]); ok {
		spec["gid"] = gid
	}
	if system, ok := flag(st, "system"); ok {
		spec["system"] = system
	}
	setIf(spec, "members", strList(st["members"]))
	return spec, nil
}

// declareSSHKey writes the account. The record keeps the key's
// fingerprint and not the key, and the command of a forced command is
// sealed.
func declareSSHKey(c *declareContext, id string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	notes := []string{"key not written: the record holds its fingerprint, not the key"}
	if user, _, ok := strings.Cut(id, "/"); ok {
		setIf(spec, "user", user)
	}
	var options []any
	for _, o := range strList(st["options"]) {
		if o == "command" && c.sensitive("command") {
			notes = append(notes, "option command left out: the command is sensitive")
			continue
		}
		options = append(options, o)
	}
	setIf(spec, "options", options)
	return spec, notes
}

// declareSudoRule declares a file that holds one rule. A file with
// several rules, aliases or Defaults lines is more than the spec of a
// rule says: it is declared by its File resource.
func declareSudoRule(c *declareContext, id string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	rules, _ := st["rules"].([]any)
	aliases, _ := st["aliases"].([]any)
	defaults, _ := st["defaults"].([]any)
	includes, _ := st["includes"].([]any)
	if len(rules) != 1 || len(aliases)+len(defaults)+len(includes) > 0 {
		return spec, []string{fmt.Sprintf("rules not written: the file holds %d rules, %d aliases, %d Defaults lines and %d includes, more than one rule declares",
			len(rules), len(aliases), len(defaults), len(includes))}
	}
	rule, _ := rules[0].(map[string]any)
	var users []any
	for _, u := range strList(rule["users"]) {
		name, _ := u.(string)
		if g, ok := strings.CutPrefix(name, "%"); ok && len(strList(rule["users"])) == 1 {
			spec["group"] = g
			continue
		}
		users = append(users, u)
	}
	setIf(spec, "users", users)
	setIf(spec, "hosts", strList(rule["hosts"]))
	if run, ok := rule["runAs"].(string); ok {
		setIf(spec, "runAs", run)
	} else {
		spec["runAs"] = "root"
	}
	if no, ok := flag(rule, "nopasswd"); ok {
		spec["nopasswd"] = no
	}
	var notes []string
	var commands []any
	why := ""
	for _, sealed := range strList(rule["commands"]) {
		text, w := c.shownText(id, fmt.Sprint(sealed))
		if w != "" {
			why = w
			break
		}
		commands = append(commands, text)
	}
	if why != "" {
		notes = append(notes, "commands left out: "+why)
	} else {
		setIf(spec, "commands", commands)
	}
	return spec, notes
}

func declareCron(c *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	var notes []string
	setIf(spec, "user", str(st, "user"))
	switch src := str(st, "source"); src {
	case "usercrontab":
		spec["location"] = "usercrontab"
	case "cron.d":
		spec["location"] = "cron.d"
	case "crontab":
		notes = append(notes, "location not written: the entry is in /etc/crontab, which a declaration cannot place")
	case "periodic":
		notes = append(notes, "schedule not written: a script of the "+str(st, "period")+" folder, run by the system")
	}
	if sched := str(st, "schedule"); strings.HasPrefix(sched, "@") {
		spec["special"] = sched
	} else if f := strings.Fields(sched); len(f) == 5 {
		for i, name := range []string{"minute", "hour", "day", "month", "weekday"} {
			spec[name] = f[i]
		}
	}
	if env, ok := st["env"].(map[string]any); ok && len(env) > 0 {
		spec["env"] = env
	}
	if text, why := c.shownText(str(st, "file"), str(st, "command")); why != "" {
		notes = append(notes, "command left out: "+why)
	} else {
		spec["command"] = text
	}
	return spec, notes
}

func declareFirewallRule(_ *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	if str(st, "entry") == "policy" {
		return spec, []string{"default policy " + str(st, "policy") + " of " + policyScope(st) + ", which a rule does not declare"}
	}
	var notes []string
	switch dir := str(st, "direction"); dir {
	case "in", "out":
		spec["direction"] = dir
	}
	setIf(spec, "protocol", str(st, "protocol"))
	setIf(spec, "port", str(st, "port"))
	setIf(spec, "source", str(st, "source"))
	setIf(spec, "destination", str(st, "destination"))
	switch act := str(st, "action"); act {
	case "accept", "drop", "reject":
		spec["action"] = act
	case "":
	default:
		notes = append(notes, "action "+act+" not written: a rule declares accept, drop or reject")
	}
	setIf(spec, "comment", str(st, "comment"))
	setIf(spec, "backend", str(st, "backend"))
	return spec, notes
}

// policyScope names where a default policy applies.
func policyScope(st map[string]any) string {
	switch {
	case str(st, "zone") != "":
		return "zone " + str(st, "zone")
	case str(st, "table") != "":
		return "chain " + str(st, "table") + " " + str(st, "chain")
	}
	return str(st, "chain")
}

func declareSysctl(_ *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	live, hasLive := st["live"].(string)
	persisted, hasPersisted := st["persisted"].(string)
	switch {
	case hasLive:
		spec["value"] = words(live)
	case hasPersisted:
		spec["value"] = words(persisted)
	}
	if !hasPersisted {
		// No file sets it: the value holds until the next boot.
		spec["persist"] = false
	}
	return spec, nil
}

// passwordOptions are the mount options that carry a password; the record
// keeps their name and the keyed hash of their value elsewhere.
var passwordOptions = map[string]bool{"password": true, "pass": true, "password2": true, "pass2": true}

func declareMount(c *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	var notes []string
	fstab, inFstab := st["fstab"].(map[string]any)
	live, mounted := st["live"].(map[string]any)
	src := fstab
	if !inFstab {
		src = live
	}
	setIf(spec, "device", str(src, "device"))
	setIf(spec, "fstype", str(src, "fstype"))
	if opts := str(src, "options"); opts != "" {
		var kept []string
		for _, o := range strings.Split(opts, ",") {
			name, _, _ := strings.Cut(o, "=")
			if passwordOptions[name] {
				notes = append(notes, "option "+name+" left out: it is sensitive")
				continue
			}
			kept = append(kept, o)
		}
		text := strings.Join(kept, ",")
		if why := c.optionsLeftOut(inFstab, text); why != "" {
			notes = append(notes, "options left out: "+why)
		} else {
			spec["options"] = text
		}
	}
	if n, ok := intOf(fstab["dump"]); ok {
		spec["dump"] = n
	}
	if n, ok := intOf(fstab["pass"]); ok {
		spec["pass"] = n
	}
	switch {
	case inFstab && !mounted:
		spec["ensure"] = "unmounted"
	case !inFstab:
		notes = append(notes, "mounted, and not in /etc/fstab")
	}
	return spec, notes
}

// fstabPath is the file the options of a mount in the table are read from;
// the options of a mount that is not in it are read from the kernel's list
// of mounts, which every user can read.
const fstabPath = "/etc/fstab"

// optionsLeftOut says why the options of a mount are not written, by the
// rule of a file's content, or "" when they are.
func (c *declareContext) optionsLeftOut(inFstab bool, opts string) string {
	if !inFstab {
		return ""
	}
	if why := c.readableBy(fstabPath); why != "" {
		return why
	}
	if r := files.Secret(fstabPath, []byte(opts)); r != "" {
		return "they look like they hold a secret: " + r
	}
	return ""
}

func declareSwap(_ *declareContext, _ string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	var notes []string
	active, _ := flag(st, "active")
	inFstab, _ := flag(st, "inFstab")
	switch {
	case inFstab && !active:
		spec["ensure"] = "present"
	case !inFstab:
		notes = append(notes, "in use, and not in /etc/fstab")
	}
	if fstab, ok := st["fstab"].(map[string]any); ok {
		setIf(spec, "options", str(fstab, "options"))
	}
	if file, ok := st["file"].(map[string]any); ok {
		if n, ok := intOf(file["sizeBytes"]); ok {
			spec["sizeBytes"] = n
		}
	}
	return spec, notes
}

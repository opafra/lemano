// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/files"
	"github.com/opafra/lemano/internal/targets"
)

// Options say how paths in the inventory are read.
type Options struct {
	// Home is the home directory a leading ~ in a key file path stands
	// for. Empty means ~ cannot be expanded.
	Home string
	// Cwd is the directory a relative key file path is read against: the
	// one the import runs in, where Ansible runs from.
	Cwd string
	// LookupHome returns the home directory of a user, for a ~user path;
	// nil means the system's user database.
	LookupHome func(name string) (string, error)
	// References is set when Ansible can be asked again, at each use, for
	// the passwords of the hosts (the inventory was read from a live
	// source, not from a saved output): a host's password variables then
	// become ansible:// references to Inventories. Without it they are
	// only named in a warning.
	References bool
	// Inventories are the sources the references name, as written in the
	// target file: relative to the file's directory.
	Inventories []string
	// Config is the Ansible configuration file that was in effect, as the
	// references write it (relative to the target file's folder); empty when
	// none was.
	Config string
}

// Host is one inventory host, mapped to a target.
type Host struct {
	// Name is the target's name: the inventory name made a valid target
	// name (see [Rename]) when it is not one.
	Name string `json:"name"`
	// Inventory is the host's name in the inventory.
	Inventory string `json:"inventory"`
	// Address is the target's host: ansible_host, else the inventory name.
	Address string `json:"address"`
	// Port is the SSH port; 0 when the inventory does not set one.
	Port int `json:"port,omitempty"`
	// User is the login; empty when the inventory does not set one.
	User string `json:"user,omitempty"`
	// KeyFile is the absolute path of the private key file; empty when the
	// inventory names none.
	KeyFile string `json:"keyFile,omitempty"`
	// ConnectTimeout is the connection limit in seconds; 0 when it is
	// Lemano's default, which the target then leaves unwritten.
	ConnectTimeout int `json:"connectTimeout,omitempty"`
	// ProxyJump and ProxyCommand come from the ssh arguments.
	ProxyJump    string `json:"proxyJump,omitempty"`
	ProxyCommand string `json:"-"` // may hold a secret: never in a report
	// PrivilegeUser is set when escalation is not sudo, or is off, so that
	// the pass is declared to run as the login user.
	PrivilegeUser bool `json:"privilegeUser,omitempty"`
	// UserFiles are the users whose own files the target reads, from the
	// variable lemano_user_files; nil when the host sets none.
	UserFiles *v1alpha1.UserFiles `json:"userFiles,omitempty"`
	// Password and SudoPassword are ansible:// references (see
	// an ansible:// reference) to the login and sudo passwords of the
	// host, which Ansible gives at each use; PasswordVars names the
	// variables that made the references. Never a password.
	Password, SudoPassword string   `json:"-"`
	PasswordVars           []string `json:"passwordVars,omitempty"`
	// Groups are the groups the host is in, direct and inherited, whose
	// names fit a label; each becomes the label ansible.lemano.<group>.
	Groups []string `json:"groups,omitempty"`
	// HostLabel is set when the inventory name is kept in the label
	// [ImportedHostLabel]; a renamed host whose name cannot be a
	// label value has it in a comment instead.
	HostLabel bool `json:"hostLabel,omitempty"`
	// Notes explain a choice in the generated file, as comments.
	Notes []string `json:"notes,omitempty"`
}

// The kinds of a [Skip].
const (
	// SkipNotSSH: the host is not reached over SSH, so it is not a target.
	SkipNotSSH = "notSSH"
	// SkipFailed: the host should be a target and could not be made one;
	// the inventory has a value Ansible cannot evaluate or a target cannot
	// hold, which only the inventory's owner can fix.
	SkipFailed = "failed"
)

// Skip is a host that was not imported, and why.
type Skip struct {
	// Host is the host's name in the inventory.
	Host string `json:"host"`
	// Name is the target name it would have, which an earlier import may
	// have written.
	Name   string `json:"name"`
	Reason string `json:"reason"`
	// Kind is [SkipNotSSH] or [SkipFailed].
	Kind string `json:"kind"`
}

// Rename is a host whose target name differs from its inventory name.
type Rename struct {
	Inventory string `json:"inventory"`
	Name      string `json:"name"`
	Reason    string `json:"reason"`
	// Label is set when the inventory name is kept in a label, and not
	// set when it is in a comment of the document.
	Label bool `json:"label"`
}

// Warning is something the import left out or did not store. Variable names
// the variable or option; a value never appears in a Warning.
type Warning struct {
	Host     string `json:"host"`
	Variable string `json:"variable"`
	Message  string `json:"message"`
}

// BadGroup is a group that cannot be a label, and why. Its hosts are
// imported without it.
type BadGroup struct {
	Group  string `json:"group"`
	Reason string `json:"reason"`
	Hosts  int    `json:"hosts"`
}

// Result is what [Convert] made of an inventory.
type Result struct {
	// Hosts are the hosts to write as targets, sorted by target name.
	Hosts []Host
	// Skipped are the hosts left out, sorted by inventory name.
	Skipped []Skip
	// Renames are the imported hosts whose name changed, sorted by
	// inventory name.
	Renames []Rename
	// Warnings are sorted by host and variable.
	Warnings []Warning
	// Referenced are the password variables that became references, for
	// the hosts imported, sorted by host and variable. Information, not a
	// warning: the password is asked of Ansible at each use.
	Referenced []Warning
	// BadGroups are sorted by name.
	BadGroups []BadGroup
}

// secretVars are the variables that hold a password, a key or a passphrase
// for a connection. Their values are never read: a warning names them.
var secretVars = []string{
	"ansible_password", "ansible_ssh_pass", "ansible_ssh_password",
	"ansible_become_password", "ansible_become_pass",
	"ansible_sudo_pass", "ansible_sudo_password", "ansible_su_pass", "ansible_su_password",
	"ansible_private_key", "ansible_ssh_private_key",
	"ansible_private_key_passphrase", "ansible_ssh_private_key_passphrase",
}

// otherSSHVars are connection variables that have no counterpart in a
// target.
var otherSSHVars = []string{"ansible_ssh_args", "ansible_ssh_executable"}

// Variables that map to a target, in the order Ansible reads them (the
// first one set wins).
var (
	hostVars       = []string{"ansible_host", "ansible_ssh_host"}
	portVars       = []string{"ansible_port", "ansible_ssh_port"}
	userVars       = []string{"ansible_user", "ansible_ssh_user"}
	keyFileVars    = []string{"ansible_private_key_file", "ansible_ssh_private_key_file"}
	timeoutVars    = []string{"ansible_ssh_timeout"}
	connectionVars = []string{"ansible_connection"}
	becomeVars     = []string{"ansible_become_method"}
)

// sshConnections are the values of ansible_connection that reach the host
// over SSH, with or without their collection prefix.
var sshConnections = []string{"ssh", "smart", "paramiko", "paramiko_ssh"}

// maxConnectSeconds is the largest connect limit that is a valid duration.
const maxConnectSeconds = int(math.MaxInt64 / int64(time.Second))

// Convert maps the hosts of inv to targets.
//
// The values come from inv.Values, which Ansible evaluated, when there are
// any, so that templates and vault-encrypted values are the final ones; an
// inventory read from a saved file has only the printed variables, and a
// host with a template or a vault value in a variable that a target is made
// of is then not imported, with the reason, since a guessed setting is a
// setting that is wrong.
//
// Every host gets a valid target name (see [Rename]). A host is left out
// only when it is not reached over SSH, or when it has a value that cannot
// be a target, which the reason says; those are listed in Skipped, and
// nothing about them is guessed. What is not imported but a reader would
// expect to be, passwords above all, is a warning that names the variable
// and the host.
//
// Convert reads the values of the few variables it maps and no others. It
// returns an error only when a target it wrote does not read back as it
// was meant, which is a bug.
func Convert(inv *Inventory, opts Options) (*Result, error) {
	res := &Result{}
	parents := parentGroups(inv)
	badGroups := map[string]*BadGroup{}
	inventoryNames := inv.HostNames()
	names := mapNames(inventoryNames)

	for _, orig := range inventoryNames {
		nm := names[orig]
		skip := func(kind, reason string) {
			res.Skipped = append(res.Skipped, Skip{Host: orig, Name: nm.name, Reason: reason, Kind: kind})
		}
		h, kind, reason, warns := mapHost(inv, orig, opts)
		if reason != "" {
			skip(kind, reason)
			continue
		}
		h.Name = nm.name
		if h.Name != orig {
			h.HostLabel = targets.ValidLabelValue(orig)
			if !h.HostLabel {
				h.Notes = append(h.Notes, "inventory name: "+oneLine(orig))
				warns = append(warns, Warning{Host: orig, Variable: "name", Message: "cannot be a label value: the inventory name is in a comment of the target"})
			}
		}
		for _, g := range groupsOf(inv, parents, orig) {
			if _, err := ImportedLabel(g); err != nil {
				bg := badGroups[g]
				if bg == nil {
					bg = &BadGroup{Group: g, Reason: err.Error()}
					badGroups[g] = bg
				}
				bg.Hosts++
				continue
			}
			h.Groups = append(h.Groups, g)
		}
		if reason, err := checkHost(&h); err != nil {
			return nil, err
		} else if reason != "" {
			skip(SkipFailed, reason)
			continue
		}
		res.Hosts = append(res.Hosts, h)
		res.Warnings = append(res.Warnings, warns...)
		for _, v := range h.PasswordVars {
			res.Referenced = append(res.Referenced, Warning{Host: orig, Variable: v, Message: "password taken from the inventory at each run, never stored"})
		}
		if h.Name != orig {
			res.Renames = append(res.Renames, Rename{Inventory: orig, Name: h.Name, Reason: nm.reason, Label: h.HostLabel})
		}
	}
	slices.SortFunc(res.Hosts, func(a, b Host) int { return strings.Compare(a.Name, b.Name) })
	for _, g := range slices.Sorted(maps.Keys(badGroups)) {
		res.BadGroups = append(res.BadGroups, *badGroups[g])
	}
	slices.SortFunc(res.Warnings, func(a, b Warning) int {
		return strings.Compare(a.Host+"\x00"+a.Variable+"\x00"+a.Message, b.Host+"\x00"+b.Variable+"\x00"+b.Message)
	})
	slices.SortFunc(res.Referenced, func(a, b Warning) int {
		return strings.Compare(a.Host+"\x00"+a.Variable, b.Host+"\x00"+b.Variable)
	})
	return res, nil
}

// varValue is the result of reading one variable.
type varValue struct {
	Name   string // the variable that was set
	Text   string
	Set    bool
	Reason string // set when the variable is present and cannot be read as text
	// Config is set when the value is the Ansible configuration's, because
	// the host sets none; Name then names the setting.
	Config bool
}

// readOr reads the first of names the host sets; when it sets none, the
// value Ansible's configuration gives the connection (the plugin option
// option, from ansible.cfg or the environment), which Ansible evaluated in
// the same run. A saved output has no such value.
func (s source) readOr(names []string, option, label string) varValue {
	v := s.read(names...)
	if v.Set || v.Reason != "" || !s.evaluated {
		return v
	}
	c := s.read(configKey(option))
	c.Name, c.Config = label+" of the Ansible configuration", true
	if c.Reason != "" {
		c.Reason = c.Name + " is not a text value"
	}
	return c
}

// source is where one host's variables are read from: the values Ansible
// evaluated, or the variables as ansible-inventory printed them.
type source struct {
	vars      map[string]any
	evaluated bool
}

// read returns the first of names that the host sets, as Ansible does. A
// value that is not text or a number has a Reason and no Text, and never
// leaves a trace of its content. An empty text is not set.
//
// A printed value that is a template or vault-encrypted has a Reason too:
// only Ansible can render it, so it was not rendered.
func (s source) read(names ...string) varValue {
	for _, n := range names {
		raw, ok := s.vars[n]
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case string:
			if v == "" {
				continue
			}
			if !s.evaluated && (strings.Contains(v, "{{") || strings.Contains(v, "{%") || strings.Contains(v, "{#")) {
				return varValue{Name: n, Reason: n + " is a template, which the saved output does not evaluate: " + needAnsible}
			}
			if strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
				return varValue{Name: n, Reason: n + " has a control character"}
			}
			return varValue{Name: n, Text: v, Set: true}
		case json.Number:
			return varValue{Name: n, Text: v.String(), Set: true}
		case []any:
			if len(v) == 0 {
				continue // what the config lookup answers for an option the plugin does not have
			}
		case map[string]any:
			if _, vault := v["__ansible_vault"]; vault && !s.evaluated {
				return varValue{Name: n, Reason: n + " is vault-encrypted, which the saved output does not decrypt: " + needAnsible}
			}
		}
		return varValue{Name: n, Reason: n + " is not a text value"}
	}
	return varValue{}
}

// needAnsible says how to have a template or a vault value resolved.
const needAnsible = "only Ansible can resolve it: run the import on a machine with Ansible installed, without --from-json, " +
	"and copy the target file it generates (it holds the final values and no password) to where it is needed"

// readBool reads a variable as Ansible reads a boolean. ok is false when the
// variable is not set or is not a boolean.
func (s source) readBool(name string) (value, ok bool) {
	switch v := s.vars[name].(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "yes", "true", "y", "t", "on", "1":
			return true, true
		case "no", "false", "n", "f", "off", "0":
			return false, true
		}
	case json.Number:
		switch v.String() {
		case "1":
			return true, true
		case "0":
			return false, true
		}
	}
	return false, false
}

// mapHost maps one host's variables. A non-empty reason says why the host
// is not imported, and kind says which kind of skip that is.
func mapHost(inv *Inventory, name string, opts Options) (h Host, kind, reason string, warns []Warning) {
	raw := source{vars: inv.Hosts[name]}
	src := raw
	h = Host{Inventory: name, Address: name}
	fail := func(reason string) (Host, string, string, []Warning) { return h, SkipFailed, reason, nil }

	// A host that is plainly not SSH needs nothing evaluated, and its
	// connection plugin may not be installed here to evaluate it with.
	rawConn := raw.read(connectionVars...)
	if rawConn.Set && !isSSHConnection(rawConn.Text) {
		return h, SkipNotSSH, "ansible_connection is " + printable(rawConn.Text) + ", not SSH", nil
	}
	if inv.Evaluated {
		if msg := inv.Failed[name]; msg != "" {
			return fail("Ansible could not evaluate its variables: " + msg)
		}
		src = source{vars: inv.Values[name], evaluated: true}
		if conn := src.read(connectionVars...); conn.Reason != "" {
			return fail(conn.Reason)
		} else if conn.Set && !isSSHConnection(conn.Text) {
			return h, SkipNotSSH, "ansible_connection is " + printable(conn.Text) + ", not SSH", nil
		}
	} else if rawConn.Reason != "" {
		return fail(rawConn.Reason)
	}

	if v := src.read(hostVars...); v.Reason != "" {
		return fail(v.Reason)
	} else if v.Set {
		h.Address = v.Text
	}
	// An inventory variable wins; when the host sets none, the value Ansible
	// itself would use from its configuration (ansible.cfg, ANSIBLE_*)
	// applies, so that Lemano connects as Ansible does.
	configured := func(v varValue) varValue {
		if v.Set && v.Config {
			h.Notes = append(h.Notes, v.Name+" is used: the inventory does not set it")
		}
		return v
	}
	if v := configured(src.readOr(portVars, "port", "remote_port")); v.Reason != "" {
		return fail(v.Reason)
	} else if v.Set {
		port, err := strconv.Atoi(v.Text)
		if err != nil || port < 1 || port > 65535 {
			return fail(v.Name + " is not a port number from 1 to 65535")
		}
		h.Port = port
	}
	if v := configured(src.readOr(userVars, "remote_user", "remote_user")); v.Reason != "" {
		return fail(v.Reason)
	} else if v.Set {
		h.User = v.Text
	}
	if v := configured(src.readOr(keyFileVars, "private_key_file", "private_key_file")); v.Reason != "" {
		return fail(v.Reason)
	} else if v.Set {
		path, relative, why := resolveKeyPath(v.Text, opts)
		if why != "" {
			return fail(v.Name + " " + why)
		}
		h.KeyFile = path
		if relative {
			h.Notes = append(h.Notes, v.Name+" is relative: read against the directory the import ran in")
		}
	}

	// Ansible's configuration always answers, with its own default when
	// nothing is set, so only a value that differs from Lemano's is kept
	// and noted.
	if v := src.readOr(timeoutVars, "timeout", "timeout"); v.Reason != "" {
		return fail(v.Reason)
	} else if v.Set {
		secs, err := strconv.Atoi(v.Text)
		if err != nil || secs < 1 || secs > maxConnectSeconds {
			return fail(v.Name + " is not a whole number of seconds, 1 or more")
		}
		if time.Duration(secs)*time.Second != connector.DefaultConnectTimeout {
			h.ConnectTimeout = secs
			configured(v)
		}
	}

	if uf, why := src.userFiles(); why != "" {
		return fail(why)
	} else if uf != nil {
		h.UserFiles = uf
	}

	var args []string
	var argsFromConfig []string
	for _, a := range []struct{ variable, option string }{
		{"ansible_ssh_common_args", "ssh_common_args"},
		{"ansible_ssh_extra_args", "ssh_extra_args"},
	} {
		v := src.readOr([]string{a.variable}, a.option, a.option)
		if v.Reason != "" {
			return fail(v.Reason)
		}
		if v.Set {
			args = append(args, v.Text)
			if v.Config {
				argsFromConfig = append(argsFromConfig, v.Name)
			}
		}
	}
	// common args come before extra args on ssh's command line, so they
	// are read first, and the first value of an option wins.
	sshOpts, err := parseSSHArgs(strings.Join(args, " "))
	if err != nil {
		return fail("ansible_ssh_common_args or ansible_ssh_extra_args: " + err.Error())
	}
	h.ProxyJump, h.ProxyCommand = sshOpts.ProxyJump, sshOpts.ProxyCommand
	if len(argsFromConfig) > 0 && (h.ProxyJump != "" || h.ProxyCommand != "") {
		h.Notes = append(h.Notes, strings.Join(argsFromConfig, " and ")+" is used: the inventory does not set it")
	}
	if looksLikeSecretCommand(h.ProxyCommand) {
		// The host is imported, without a command that would carry a
		// credential into a file.
		h.ProxyCommand = ""
		h.Notes = append(h.Notes, "proxyCommand is not imported: it looks like it holds a password or a token")
		warns = append(warns, Warning{Host: name, Variable: "ProxyCommand", Message: "looks like it holds a password or a token and is not imported: the target has no proxyCommand"})
	}
	for _, o := range sshOpts.NotImported {
		warns = append(warns, Warning{Host: name, Variable: o.Option, Message: "ssh option " + o.Reason})
	}

	if become, ok := src.readBool("ansible_become"); ok && !become {
		h.PrivilegeUser = true
		h.Notes = append(h.Notes, "ansible_become is false: the privilege is user, because lemano escalates with sudo -n only when it is on")
	}
	if v := src.read(becomeVars...); v.Reason != "" {
		warns = append(warns, Warning{Host: name, Variable: v.Name, Message: v.Reason + "; the privilege is left at its default"})
	} else if v.Set && !isSudo(v.Text) {
		h.PrivilegeUser = true
		h.Notes = append(h.Notes, "ansible_become_method is "+printable(v.Text)+": the privilege is user, because lemano escalates with sudo -n only")
	}

	for _, n := range secretVars {
		if _, ok := raw.vars[n]; ok && !slices.Contains(loginPasswordVars, n) && !slices.Contains(sudoPasswordVars, n) {
			warns = append(warns, Warning{Host: name, Variable: n, Message: "is set and is never stored"})
		}
	}
	warns = append(warns, referencePasswords(&h, raw.vars, opts)...)
	for _, n := range otherSSHVars {
		if _, ok := raw.vars[n]; ok {
			warns = append(warns, Warning{Host: name, Variable: n, Message: "has no counterpart in a target and is not imported"})
		}
	}
	return h, "", "", warns
}

// referencePasswords turns the password variables of a host into
// ansible:// references, when Ansible can be asked for them again, and
// returns what is not turned into one as warnings. It reads no value: only
// whether a variable is set. A variable that is set and empty is ignored,
// as Ansible ignores it.
func referencePasswords(h *Host, vars map[string]any, opts Options) []Warning {
	var warns []Warning
	for _, p := range []struct {
		names []string
		sudo  bool
		dst   *string
	}{
		{loginPasswordVars, false, &h.Password},
		{sudoPasswordVars, true, &h.SudoPassword},
	} {
		var set []string
		for _, n := range p.names {
			if v, ok := vars[n]; ok && !emptyValue(v) {
				set = append(set, n)
			}
		}
		if len(set) == 0 {
			continue
		}
		unreferenced := func(why string) {
			for _, n := range set {
				warns = append(warns, Warning{Host: h.Inventory, Variable: n, Message: "is set and is never stored" + why})
			}
		}
		switch {
		case !opts.References:
			unreferenced("")
		case p.sudo && h.PrivilegeUser:
			unreferenced(": the privilege is user, which uses no sudo password, so none is referenced")
		case !ValidAnsibleHost(h.Inventory):
			unreferenced(": the host name has characters that Ansible reads as a pattern, so no ansible:// reference can name it")
		default:
			ref := Ref{Host: h.Inventory, Inventories: opts.Inventories, Config: opts.Config}.String()
			if _, err := ParseRef(ref); err != nil {
				unreferenced(": no ansible:// reference can be made (" + err.Error() + ")")
				continue
			}
			*p.dst = ref
			h.PasswordVars = append(h.PasswordVars, set...)
		}
	}
	return warns
}

// emptyValue reports whether a variable is set to nothing, which Ansible
// takes for not set.
func emptyValue(v any) bool {
	if v == nil {
		return true
	}
	s, ok := v.(string)
	return ok && s == ""
}

func isSSHConnection(v string) bool {
	return slices.Contains(sshConnections, trimCollection(v))
}

func isSudo(v string) bool { return trimCollection(v) == "sudo" }

// trimCollection drops the collection a plugin name may be written with.
func trimCollection(v string) string {
	for _, p := range []string{"ansible.builtin.", "ansible.legacy."} {
		if rest, ok := strings.CutPrefix(v, p); ok {
			return rest
		}
	}
	return v
}

// printable returns v if it is short and plain enough to put in a message,
// else a stand-in: the values it is used for (a connection or a method
// name) are short words.
func printable(v string) string {
	if v == "" || len(v) > 40 {
		return "an unusual value"
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !isAlnum(c) && c != '_' && c != '.' && c != '-' {
			return "an unusual value"
		}
	}
	return v
}

// resolveKeyPath makes a key file path absolute as Ansible reads it: ~ and
// ~/ are the home directory, ~user the home directory of that user, a
// relative path is relative to the current directory. The path is not
// opened.
func resolveKeyPath(p string, o Options) (path string, relative bool, reason string) {
	switch {
	case p == "~" || strings.HasPrefix(p, "~/"):
		if o.Home == "" {
			return "", false, "starts with ~ and the home directory is unknown"
		}
		p = filepath.Join(o.Home, p[1:])
	case strings.HasPrefix(p, "~"):
		name, rest, _ := strings.Cut(p[1:], "/")
		lookup := o.LookupHome
		if lookup == nil {
			lookup = userHome
		}
		home, err := lookup(name)
		if err != nil || home == "" {
			return "", false, "names the home directory of a user that does not exist on this machine"
		}
		p = filepath.Join(home, rest)
	case !filepath.IsAbs(p):
		if o.Cwd == "" {
			return "", false, "is relative and the current directory is unknown"
		}
		p, relative = filepath.Join(o.Cwd, p), true
	}
	p = filepath.Clean(p)
	if p == "/" {
		return "", false, "is not a file"
	}
	return p, relative, ""
}

// userHome is the home directory of a user in the system's user database.
func userHome(name string) (string, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

// secretWords mark a command that carries a credential. The match is
// deliberately loose: a command wrongly kept out can be written by hand,
// and a password stored by mistake cannot be taken back from the files it
// was copied to.
var secretWords = []string{"sshpass", "password", "passwd", "passphrase", "secret", "token"}

// sshOptionNames matches the ssh_config keywords that hold a secret word
// in their name, given to ssh with -o ("-o Name=value", "-o Name value",
// "-oName=value"): such a keyword names a setting, not a credential.
// Only the name is removed; its value is still checked.
var sshOptionNames = regexp.MustCompile(`(?i)-o\s*(["']?)(passwordauthentication|numberofpasswordprompts)(\s*=\s*|\s+)`)

// looksLikeSecretCommand applies the command-line secret rule, then the
// looser secret words.
func looksLikeSecretCommand(cmd string) bool {
	if files.SecretCommand(cmd) != "" {
		return true
	}
	lower := strings.ToLower(sshOptionNames.ReplaceAllString(cmd, "-o $1"))
	for _, w := range secretWords {
		if strings.Contains(lower, w) {
			return true
		}
	}
	return false
}

// parentGroups maps each group to the groups that list it as a child.
func parentGroups(inv *Inventory) map[string][]string {
	parents := map[string][]string{}
	for name, g := range inv.Groups {
		for _, c := range g.Children {
			parents[c] = append(parents[c], name)
		}
	}
	return parents
}

// groupsOf returns the groups a host is in, direct and inherited through
// child groups, without all and ungrouped, sorted.
func groupsOf(inv *Inventory, parents map[string][]string, host string) []string {
	seen := map[string]bool{}
	var queue []string
	for name, g := range inv.Groups {
		if slices.Contains(g.Hosts, host) {
			queue = append(queue, name)
		}
	}
	for len(queue) > 0 {
		g := queue[0]
		queue = queue[1:]
		if seen[g] {
			continue
		}
		seen[g] = true
		queue = append(queue, parents[g]...)
	}
	delete(seen, "all")
	delete(seen, "ungrouped")
	return slices.Sorted(maps.Keys(seen))
}

// checkHost renders the host's target and has the loader read it back. A
// non-empty reason says why the loader refuses it; an error means the
// target did not read back as written.
func checkHost(h *Host) (reason string, err error) {
	text, err := renderHost(h)
	if err != nil {
		return "", err
	}
	parsed, perr := targets.Parse("import.yaml", []byte(GeneratedMarker+"\n---\n"+text))
	if perr != nil {
		var es targets.Errors
		if errors.As(perr, &es) && len(es) > 0 {
			return refusal(es[0]), nil
		}
		return "", fmt.Errorf("check the target for host %s: %w", h.Inventory, perr)
	}
	if len(parsed) != 1 || !readsBack(h, parsed[0]) {
		return "", fmt.Errorf("the target written for host %s does not read back as it was meant: this is a bug in lemano", h.Inventory)
	}
	return "", nil
}

// refusal says why the loader refuses a target, in terms of the inventory:
// the variable to fix and what is wrong with it. The loader's own message
// can repeat the value, which a report must not do for a variable that
// could hold a secret, so the words are fixed per field.
func refusal(e *targets.Error) string {
	if strings.HasPrefix(e.Path, "spec.discovery.userFiles") {
		// The loader's message can quote the value.
		switch {
		case strings.Contains(e.Path, ".users"):
			return UserFilesVar + " is not valid: a user is named with letters, digits, '.', '_' and '-', up to 256, not starting with '-', once"
		case strings.Contains(e.Path, ".paths"):
			return UserFilesVar + " is not valid: a path is relative to the home, without '.' or '..', not empty, once"
		}
		return UserFilesVar + " is not valid"
	}
	switch e.Path {
	case "spec.connector.host":
		return "ansible_host is not a valid host name or address (letters, digits, '-', '_' and '.', or an IP address)"
	case "spec.connector.user":
		return "ansible_user is not a valid login: it is longer than 256 characters, or has a space or a control character"
	case "spec.connector.credential":
		return "the private key file path (ansible_private_key_file) is not valid: it is empty after '~' or has a control character"
	case "spec.connector.password", "spec.connector.sudoPassword":
		return "the password reference made for it is not valid: the inventory sources it names are not usable in a reference"
	case "spec.connector.proxyJump", "spec.connector.proxyCommand":
		// These messages name the hop and the rule and never the value.
		return "ansible_ssh_common_args or ansible_ssh_extra_args: " + e.Message
	}
	return "the target is refused at " + e.Path
}

// readsBack reports whether t holds what h says.
func readsBack(h *Host, t targets.Target) bool {
	c := t.Connector
	wantPort := h.Port
	if wantPort == 0 {
		wantPort = 22
	}
	if t.Name != h.Name || c.Host != h.Address || c.Port != wantPort || c.ProxyJump != h.ProxyJump || c.ProxyCommand != h.ProxyCommand {
		return false
	}
	if h.User != "" && c.User != h.User {
		return false
	}
	wantConnect := connector.DefaultConnectTimeout
	if h.ConnectTimeout != 0 {
		wantConnect = time.Duration(h.ConnectTimeout) * time.Second
	}
	if c.Timeouts.Connect != wantConnect {
		return false
	}
	if (c.Privilege == targets.PrivilegeUser) != h.PrivilegeUser {
		return false
	}
	wantCred := "agent"
	if h.KeyFile != "" {
		wantCred = "file:" + h.KeyFile
	}
	if c.Credential != wantCred {
		return false
	}
	// A reference reads back as it was written: the loader checks its
	// form and leaves the rest to the credential helper.
	for _, p := range [][2]string{{h.Password, c.Password}, {h.SudoPassword, c.SudoPassword}} {
		if p[0] != p[1] {
			return false
		}
	}
	if !userFilesRead(h.UserFiles, t.Discovery.UserFiles) {
		return false
	}
	wantLabels := len(h.Groups)
	if h.HostLabel {
		wantLabels++
		if t.Labels[ImportedHostLabel] != h.Inventory {
			return false
		}
	}
	if len(t.Labels) != wantLabels {
		return false
	}
	for _, g := range h.Groups {
		if t.Labels[ImportedLabelPrefix+g] != "true" {
			return false
		}
	}
	return true
}

// userFilesRead reports whether a target's user files are the host's.
func userFilesRead(want *v1alpha1.UserFiles, got targets.UserFiles) bool {
	if want == nil {
		return len(got.Users) == 0
	}
	return slices.Equal(want.Users, got.Users) && want.Preset == !got.NoPreset && slices.Equal(want.Paths, got.Paths)
}

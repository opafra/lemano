// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"context"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/targets"
)

// RunInventory reads the inventory a playbook run used, with the same
// mapping as the import: each host's connection settings, and ansible://
// references for its passwords that name the inventory sources and the
// configuration file by absolute path, since the result is never written
// beside them. q holds the run's -i values, limit and vault options; cwd is
// the folder the run was started in.
func RunInventory(ctx context.Context, q Query, cwd, home string) (*Result, error) {
	inventories := q.Inventories
	inv, err := Run(ctx, q)
	if err != nil {
		return nil, err
	}
	o := Options{Home: home, Cwd: cwd, References: true, Inventories: referenceSources(inventories, cwd, "")}
	if setsPasswords(inv) {
		if cfg, err := ConfigFile(ctx); err == nil && cfg != "" {
			o.Config = referenceSource(cfg, cwd, "")
		}
	}
	return Convert(inv, o)
}

// HostSettings returns the connection settings of a host of the
// inventory as the connector of a target file holds them.
func HostSettings(h *Host) map[string]any {
	c := map[string]any{"type": targets.ConnectorSSH, "host": h.Address}
	if h.Port != 0 {
		c["port"] = h.Port
	}
	if h.User != "" {
		c["user"] = h.User
	}
	if h.KeyFile != "" {
		c["credential"] = "file:" + h.KeyFile
	}
	if h.Password != "" {
		c["password"] = h.Password
	}
	if h.SudoPassword != "" {
		c["sudoPassword"] = h.SudoPassword
	}
	if h.ProxyJump != "" {
		c["proxyJump"] = h.ProxyJump
	}
	if h.ProxyCommand != "" {
		c["proxyCommand"] = h.ProxyCommand
	}
	if h.ConnectTimeout != 0 {
		c["timeouts"] = map[string]any{"connect": connectDuration(h.ConnectTimeout)}
	}
	if h.PrivilegeUser {
		c["privilege"] = targets.PrivilegeUser
	}
	return c
}

// HostLabels returns the labels the import gives a host.
func HostLabels(h *Host) map[string]string {
	l := map[string]string{}
	for _, g := range h.Groups {
		l[ImportedLabelPrefix+g] = "true"
	}
	if h.HostLabel {
		l[ImportedHostLabel] = h.Inventory
	}
	return l
}

// LoadTargets loads the target files of folder and returns each target's
// name and labels, which is what hosts are matched by.
func LoadTargets(ctx context.Context, folder string) ([]v1alpha1.Target, error) {
	ts, err := targets.Load(ctx, folder)
	if err != nil {
		return nil, err
	}
	out := make([]v1alpha1.Target, len(ts))
	for i, t := range ts {
		out[i].Metadata = v1alpha1.ObjectMeta{Name: t.Name, Labels: t.Labels}
	}
	return out, nil
}

// RecordTool is the tool name of the runs the callback plugin records.
const RecordTool = "ansible"

// TaskResult is what the callback plugin collects about one task on one
// host: the task's name and module, the arguments that name what it
// manages, and how it ended. A loop gives one result per item.
type TaskResult struct {
	// Name is the task's name, as the play gives it.
	Name string `json:"name"`
	// Action is the module, by its fully qualified name when Ansible
	// gives it.
	Action string `json:"action"`
	// Args holds the resolved arguments that name what the task manages
	// (path, dest, name and the like): never other argument values,
	// which can hold secrets.
	Args map[string]string `json:"args,omitempty"`
	// Changed, Failed and Skipped say how the task ended.
	Changed bool `json:"changed,omitempty"`
	Failed  bool `json:"failed,omitempty"`
	Skipped bool `json:"skipped,omitempty"`
	// SkipReason is why a skipped task was skipped, as Ansible says it.
	SkipReason string `json:"skipReason,omitempty"`
	// Role is the role the task belongs to; empty for a play's own
	// tasks. Path is where the task is written, as file:line.
	Role string `json:"role,omitempty"`
	Path string `json:"path,omitempty"`
	// RunsForReal is set for a task that runs even in check mode
	// (check_mode: false).
	RunsForReal bool `json:"runsForReal,omitempty"`
	// NoDiff is set for a task that sets diff: false or no_log: Ansible
	// shows no content of it, and neither does a comparison.
	NoDiff bool `json:"noDiff,omitempty"`
	// Origins holds, for some arguments, where Ansible says the value
	// came from, as file:line. It is a hint: a value is changed there
	// only after the file is read and the key at that line holds it.
	Origins map[string]string `json:"origins,omitempty"`
	// After is the content a template task would write, from its
	// check-mode diff, given only for the files whose content a diff
	// shows. It is kept in memory, for the comparison, and never stored.
	After string `json:"after,omitempty"`
	// ContentHMAC is the HMAC-SHA256, in hex, of the inline content a copy
	// task writes, keyed with a random key of the run that only the
	// comparison and the plugin hold: the content can hold a secret, so
	// neither it nor a plain hash of it is kept. It lets the comparison
	// tell whether a file only some users can read holds that content.
	ContentHMAC string `json:"contentHmac,omitempty"`
}

// pathArgs are the arguments that name a path on the managed host, in
// the modules of ansible.builtin and ansible.posix that manage files.
var pathArgs = []string{"path", "dest", "file", "sysctl_file"}

// objectModules maps a module's short name to the kind of object its
// name argument names. A module of any collection is matched by its
// short name only for the collections that ship with Ansible or are
// maintained with it.
var objectModules = map[string]string{
	"apt": "Package", "dnf": "Package", "dnf5": "Package", "yum": "Package", "package": "Package",
	"service": "Service", "systemd": "Service", "systemd_service": "Service",
	"sysctl": "Sysctl",
	"user":   "User",
	"group":  "Group",
}

// knownCollections are the collections whose module names objectModules
// may match.
var knownCollections = []string{"ansible.builtin", "ansible.legacy", "ansible.posix", "community.general"}

// shortName returns a module's short name, and false when the module
// belongs to a collection objectModules does not cover.
func shortName(action string) (string, bool) {
	i := strings.LastIndex(action, ".")
	if i < 0 {
		return action, true
	}
	return action[i+1:], slices.Contains(knownCollections, action[:i])
}

// Hints turns the changed tasks of one host into the hints of a run:
// each path argument becomes a path hint, and the name argument of a
// module that manages packages, services, sysctl settings, users or
// groups becomes an object hint. The note is the task's name, else its
// module. Tasks that did not report a change give none.
func Hints(tasks []TaskResult) []v1alpha1.RunHint {
	var out []v1alpha1.RunHint
	seen := map[v1alpha1.RunHint]bool{}
	add := func(h v1alpha1.RunHint) {
		if !seen[h] && len(out) < v1alpha1.MaxRunHints {
			seen[h] = true
			out = append(out, h)
		}
	}
	for _, t := range tasks {
		if !t.Changed {
			continue
		}
		note := t.Name
		if note == "" {
			note = t.Action
		}
		if len(note) > v1alpha1.MaxRunNoteLength {
			note = truncate(note, v1alpha1.MaxRunNoteLength)
		}
		for _, k := range pathArgs {
			if p := t.Args[k]; strings.HasPrefix(p, "/") && validHint(p) {
				add(v1alpha1.RunHint{Path: path.Clean(p), Note: note})
			}
		}
		short, ok := shortName(t.Action)
		kind := objectModules[short]
		if !ok || kind == "" {
			continue
		}
		for _, name := range splitNames(t.Args["name"]) {
			if !validHint(name) || strings.Contains(name, "/") && kind != "Package" {
				continue
			}
			// A package named by a URL may carry a user and password,
			// which a hint never keeps.
			if u, err := url.Parse(name); err == nil && u.User != nil {
				u.User = nil
				name = u.String()
			}
			add(v1alpha1.RunHint{Object: kind + "/" + name, Note: note})
			if kind == "Service" && !strings.Contains(name, ".") {
				add(v1alpha1.RunHint{Object: kind + "/" + name + ".service", Note: note})
			}
		}
	}
	return out
}

// splitNames splits a name argument that lists several names, as the
// package modules accept ("nginx,curl").
func splitNames(s string) []string {
	var out []string
	for _, n := range strings.Split(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// validHint reports whether s can stand in a hint: not too long, no
// control characters.
func validHint(s string) bool {
	if s == "" || len(s) > v1alpha1.MaxRunHintLength {
		return false
	}
	for _, c := range s {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// truncate cuts s to at most n bytes without splitting a character.
func truncate(s string, n int) string {
	for n > 0 && n < len(s) && !utf8Start(s[n]) {
		n--
	}
	return s[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// HostTargets maps the inventory names of hosts to the names of targets:
// a target whose label of the import names the host is that host's,
// else the target that has the host's name. It returns the hosts in
// their order with their target, and the hosts that have none.
func HostTargets(hosts []string, ts []v1alpha1.Target) (mapped [][2]string, missing []string) {
	byLabel := map[string]string{}
	byName := map[string]bool{}
	for _, t := range ts {
		byName[t.Metadata.Name] = true
		if h := t.Metadata.Labels[ImportedHostLabel]; h != "" {
			byLabel[h] = t.Metadata.Name
		}
	}
	seen := map[string]bool{}
	for _, h := range hosts {
		if seen[h] {
			continue
		}
		seen[h] = true
		switch {
		case byLabel[h] != "":
			mapped = append(mapped, [2]string{h, byLabel[h]})
		case byName[h]:
			mapped = append(mapped, [2]string{h, h})
		default:
			missing = append(missing, h)
		}
	}
	return mapped, missing
}

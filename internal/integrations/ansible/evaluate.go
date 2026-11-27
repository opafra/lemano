// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"context"
	_ "embed" // the evaluation's screen output
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// evalCallback is the screen output of the evaluation, a plugin of
// Ansible's own kind.
//
//go:embed evalcallback.py
var evalCallback []byte

// evalCallbackName is the name the evaluation's screen output is selected by.
const evalCallbackName = "lemano_eval"

// maskedPlaceholder is what ansible-core 2.22 and later put in place of a
// secret in what it displays.
const maskedPlaceholder = "$REDACTED$"

// ErrMasked is the error of a value Lemano read from Ansible that holds the
// placeholder ansible-core puts in place of a secret: it is not the real
// value, so nothing is derived from it, stored or written.
var ErrMasked = errors.New("ansible-core hid part of what it evaluated behind " + maskedPlaceholder +
	", so the value is not the real one; nothing was stored or written (report this with the ansible-core version)")

// holdsMasked reports whether v, a decoded JSON value, holds the
// placeholder in a string or in a key.
func holdsMasked(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.Contains(x, maskedPlaceholder)
	case []any:
		for _, e := range x {
			if holdsMasked(e) {
				return true
			}
		}
	case map[string]any:
		for k, e := range x {
			if strings.Contains(k, maskedPlaceholder) || holdsMasked(e) {
				return true
			}
		}
	}
	return false
}

// evalEnv is the environment of an evaluation: ansibleEnv's, with the
// screen output of the evaluation as the only callback and the folder that
// holds it, which the returned function removes.
func evalEnv() (env []string, cleanup func(), err error) {
	dir, err := os.MkdirTemp("", "lemano-eval-")
	if err != nil {
		return nil, nil, fmt.Errorf("make a folder for the evaluation's output plugin: %w", err)
	}
	cleanup = func() { _ = os.RemoveAll(dir) }
	if err := os.WriteFile(filepath.Join(dir, evalCallbackName+".py"), evalCallback, 0o600); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("write the evaluation's output plugin: %w", err)
	}
	return append(ansibleEnv(),
		"ANSIBLE_LOAD_CALLBACK_PLUGINS=true",
		"ANSIBLE_STDOUT_CALLBACK="+evalCallbackName,
		"ANSIBLE_CALLBACK_PLUGINS="+dir), cleanup, nil
}

// AdHoc is the program Evaluate starts, found on PATH.
const AdHoc = "ansible"

// EvaluateTimeout is how long the evaluation may take. It is a run of
// Ansible's own engine over every host, which takes a second for a dozen
// hosts and scales with the number of hosts and with what their templates
// look up.
const EvaluateTimeout = 5 * time.Minute

// evaluateTimeout is EvaluateTimeout; tests shorten it.
var evaluateTimeout = EvaluateTimeout

// evalVars are the variables Evaluate has Ansible compute, as the
// connection plugin reads them: the ones a target is made of. ansible_become
// is computed apart, as a boolean.
var evalVars = []string{
	"ansible_connection",
	"ansible_host", "ansible_ssh_host",
	"ansible_port", "ansible_ssh_port",
	"ansible_user", "ansible_ssh_user",
	"ansible_private_key_file", "ansible_ssh_private_key_file",
	"ansible_ssh_common_args", "ansible_ssh_extra_args",
	"ansible_ssh_timeout",
	"ansible_become_method",
	UserFilesVar,
}

// evalConfig are the options of the ssh connection plugin that Ansible
// applies to every host when the inventory does not set them, from its
// configuration (ansible.cfg, ANSIBLE_REMOTE_USER and the like). They are
// asked of Ansible's own config lookup, which returns the effective value
// whatever its source, and never read from a file here.
var evalConfig = []string{"remote_user", "private_key_file", "ssh_common_args", "ssh_extra_args", "port", "timeout"}

// configKey is the name under which the evaluation reports an option.
func configKey(option string) string { return "config_" + option }

// evalArgs returns the arguments of the ansible command that evaluates the
// connection variables: the debug action, which runs on this machine and
// opens no connection, asked to print one JSON object of those variables
// and nothing else, so that no password variable is ever asked for.
func evalArgs(q Query) []string {
	var sb strings.Builder
	sb.WriteString("{{ {'inventory_hostname': inventory_hostname")
	for _, v := range evalVars {
		fmt.Fprintf(&sb, ", '%s': %s | default(none)", v, v)
	}
	for _, o := range evalConfig {
		fmt.Fprintf(&sb, ", '%s': lookup('ansible.builtin.config', '%s', plugin_type='connection', plugin_name='ssh', on_missing='skip') | default(none)", configKey(o), o)
	}
	sb.WriteString(", 'ansible_become': (ansible_become | bool) if ansible_become is defined else none")
	sb.WriteString("} | to_json }}")
	arg, _ := json.Marshal(map[string]string{"msg": sb.String()}) // a map of strings always encodes

	args := append([]string{"all"}, q.selection()...)
	return append(args, "--module-name=debug", "--args="+string(arg))
}

// ansibleEnv is what is changed in Ansible's environment for every
// evaluation, here and when a password is asked for: the plain "minimal"
// screen output (the one that is parsed), no colour, and nothing that
// records what Ansible evaluates. The evaluated values can be passwords, a
// ProxyCommand with a credential, a user name; the user's ansible.cfg can
// name a log file and callbacks that copy results into a log, a file, a
// database or a web service (a result logger, a mail or chat notifier, a
// run recorder), and none of that may see them. So:
//
//   - the log file is /dev/null (log_path);
//   - callbacks other than the screen output are not loaded: an ad-hoc
//     command loads them only when bin_ansible_callbacks is set, and that
//     is turned off here (load_callback_plugins=false);
//   - and in case a version loads them anyway, the list of enabled
//     callbacks is only the screen output's own name, and the folders
//     callbacks are searched in are none (the ones that need no enabling
//     live in those folders).
//
// ANSIBLE_CALLBACK_WHITELIST is the older name of the enabled list.
func ansibleEnv() []string {
	return []string{
		"ANSIBLE_STDOUT_CALLBACK=minimal",
		"ANSIBLE_NOCOLOR=1",
		"ANSIBLE_LOG_PATH=" + os.DevNull,
		"ANSIBLE_LOAD_CALLBACK_PLUGINS=false",
		"ANSIBLE_CALLBACKS_ENABLED=ansible.builtin.minimal",
		"ANSIBLE_CALLBACK_WHITELIST=ansible.builtin.minimal",
		"ANSIBLE_CALLBACK_PLUGINS=" + os.DevNull,
	}
}

// Evaluate has Ansible compute, for every host of inv, the final value of
// the variables a target is made of, and records them in inv.Values and
// inv.Failed.
//
// ansible-inventory --list prints variables as they are written: a
// template stays a template and a vault-encrypted value stays encrypted.
// Ansible's own engine renders and decrypts them, with the same settings
// the user's runs have (ansible.cfg, ANSIBLE_* variables, vault password
// files and ids), when a host is connected to. Evaluate runs that engine
// without connecting: the debug action runs on this machine, and a host is
// never opened a session to. It runs the lookups and filters the inventory
// contains, as any use of that inventory does.
//
// A host whose variables Ansible cannot evaluate (an undefined variable, a
// vaulted value and no vault password) is in inv.Failed with Ansible's
// message, which names the problem and holds none of the values.
//
// Like [Run], it shows no error output of Ansible, except the one-line
// message of each failed host.
func Evaluate(ctx context.Context, q Query, inv *Inventory) error {
	env, cleanup, err := evalEnv()
	if err != nil {
		return err
	}
	defer cleanup()
	out, status, err := execute(ctx, AdHoc, evalArgs(q), env, evaluateTimeout)
	if err != nil {
		return err
	}
	values, failed := parseAdHoc(out)
	for host, vals := range values {
		if holdsMasked(vals) {
			return fmt.Errorf("host %s: %w", host, ErrMasked)
		}
	}
	if len(values)+len(failed) == 0 && len(inv.Hosts) > 0 {
		return fmt.Errorf("%s printed no result for any host (exit status %d); its error output is not shown here "+
			"because it can quote the inventory, passwords included: run it by hand, with the same -i and --limit, "+
			"to see it", AdHoc, status)
	}
	for host := range inv.Hosts {
		if _, ok := values[host]; ok {
			continue
		}
		if _, ok := failed[host]; !ok {
			failed[host] = "Ansible printed no result for it"
		}
	}
	inv.Values, inv.Failed, inv.Evaluated = values, failed, true
	return nil
}

// adHocHeader is the first line of one host's result in Ansible's minimal
// screen output: "host | SUCCESS => {" and the JSON follows, up to a line
// that is a closing brace alone.
var adHocHeader = regexp.MustCompile(`^(.+) \| (SUCCESS|CHANGED|FAILED!|UNREACHABLE!) => \{$`)

// maxFailureText bounds the message kept for a failed host.
const maxFailureText = 300

// parseAdHoc reads the minimal screen output of the evaluation. The values
// come from the JSON object each successful host printed, which names the
// host itself; a failed host is named by the header line.
func parseAdHoc(out []byte) (values map[string]map[string]any, failed map[string]string) {
	values, failed = map[string]map[string]any{}, map[string]string{}
	lines := strings.Split(string(out), "\n")
	for i := 0; i < len(lines); i++ {
		m := adHocHeader.FindStringSubmatch(strings.TrimRight(lines[i], "\r"))
		if m == nil {
			continue
		}
		var body []string
		for i++; i < len(lines) && strings.TrimRight(lines[i], "\r") != "}"; i++ {
			body = append(body, lines[i])
		}
		var result struct {
			Msg any `json:"msg"`
		}
		if json.Unmarshal([]byte("{"+strings.Join(body, "\n")+"}"), &result) != nil {
			failed[m[1]] = "Ansible's result for it could not be read"
			continue
		}
		if m[2] == "SUCCESS" || m[2] == "CHANGED" {
			vals, ok := decodeValues(result.Msg)
			if !ok {
				failed[m[1]] = "Ansible's result for it could not be read"
				continue
			}
			host, _ := vals["inventory_hostname"].(string)
			if host == "" {
				host = m[1]
			}
			values[host] = vals
			continue
		}
		text, _ := result.Msg.(string)
		failed[m[1]] = failureText(text)
	}
	return values, failed
}

// decodeValues reads the JSON object a host printed, numbers kept exact.
func decodeValues(msg any) (map[string]any, bool) {
	text, ok := msg.(string)
	if !ok {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(text)))
	dec.UseNumber()
	vals := map[string]any{}
	if err := dec.Decode(&vals); err != nil {
		return nil, false
	}
	return vals, true
}

// failureText makes Ansible's message fit to print: its first line, without
// control characters, bounded.
func failureText(s string) string {
	s = strings.TrimPrefix(s, "Task failed: ")
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	s = oneLine(s)
	if utf8.RuneCountInString(s) > maxFailureText {
		s = string([]rune(s)[:maxFailureText]) + "..."
	}
	if strings.TrimSpace(s) == "" {
		return "Ansible gave no reason"
	}
	return s
}

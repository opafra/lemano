// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// PasswordPurpose says what a password is for.
type PasswordPurpose string

// The purposes of the credential helper protocol.
const (
	// PurposeLogin is the SSH login password.
	PurposeLogin PasswordPurpose = "login"
	// PurposeSudo is the password sudo asks for.
	PurposeSudo PasswordPurpose = "sudo"
)

// PasswordRequest asks for the password of one purpose.
type PasswordRequest struct {
	Ref     Ref
	Purpose PasswordPurpose
}

// PasswordResult is the password of one request, or why there is none.
// The caller wipes the password.
type PasswordResult struct {
	Secret []byte
	Err    error
}

// PasswordTimeout is how long Ansible may take to give the passwords of one
// host. It starts, reads the inventory and renders one host's variables,
// which takes a second or two; a dynamic inventory takes longer.
const PasswordTimeout = time.Minute

// passwordTimeout is PasswordTimeout; tests shorten it.
var passwordTimeout = PasswordTimeout

// maxPasswordOutput bounds what Ansible may print while giving a password:
// one line for the host asked about.
const maxPasswordOutput = 1 << 20

// The variables a password is read from, from the one Ansible prefers to the
// one it prefers least: when a host sets several, Ansible's ssh connection
// (for the login) and its sudo plugin (for sudo) use the first of these that
// is set. This is the order Ansible 2.21 was observed to use, with each
// variable holding a different value: a plugin's options are read in the
// order the plugin declares its variables and the last one set wins, so the
// list is the plugin's declaration reversed.
var (
	loginPasswordVars = []string{"ansible_ssh_password", "ansible_ssh_pass", "ansible_password"}
	sudoPasswordVars  = []string{"ansible_sudo_pass", "ansible_become_pass", "ansible_become_password"}
)

// PasswordVars returns the variables a password of this purpose is read
// from, the one that wins first.
func PasswordVars(purpose PasswordPurpose) []string {
	if purpose == PurposeSudo {
		return sudoPasswordVars
	}
	return loginPasswordVars
}

// passwordMarker starts the line the evaluation prints.
const passwordMarker = "lemano-password:"

// valueExpr returns the Jinja statements that set the variable name to the
// value of the last of vars that is set: vars run from the lowest preference
// to the highest, and a variable that is undefined or null does not count
// (an empty text does, as it does for Ansible). name is none when no
// variable is set.
func valueExpr(name string, vars []string) string {
	var sb strings.Builder
	for i, v := range vars {
		fmt.Fprintf(&sb, `{%% set %s%d = %s | default(none) %%}`, name, i, v)
	}
	sb.WriteString(`{% set ` + name + ` = none %}`)
	for i := range vars {
		fmt.Fprintf(&sb, `{%% if %[1]s%[2]d is not none %%}{%% set %[1]s = %[1]s%[2]d %%}{%% endif %%}`, name, i)
	}
	return sb.String()
}

// passwordArgs returns the arguments of the ansible command that prints the
// passwords of one host, for the purposes asked. It is the debug action,
// which runs on this machine and opens no connection, asked for one line:
// the marker, the login password and the sudo password, each in base64 so
// that no character of it needs escaping in the output, or "-" when the host
// sets none or the purpose was not asked for. The host is chosen with a
// regular expression that matches that name and no other.
func passwordArgs(ref Ref, login, sudo bool) []string {
	// The variables are read from the lowest preference to the highest, so
	// that the highest that is set is the last assignment.
	var tpl strings.Builder
	field := func(name string, vars []string, asked bool) string {
		if !asked {
			return `"-"`
		}
		low := make([]string, len(vars))
		for i, v := range vars {
			low[len(vars)-1-i] = v
		}
		tpl.WriteString(valueExpr(name, low))
		return fmt.Sprintf(`((%[1]s | string | b64encode) if (%[1]s is not none and (%[1]s | string) != "") else "-")`, name)
	}
	l := field("l", loginPasswordVars, login)
	s := field("s", sudoPasswordVars, sudo)
	tpl.WriteString(`{{ "` + passwordMarker + `" ~ ` + l + ` ~ ":" ~ ` + s + ` }}`)
	arg, _ := json.Marshal(map[string]string{"msg": tpl.String()}) // a map of strings always encodes

	q := Query{Inventories: ref.Inventories, Limit: "~^" + regexp.QuoteMeta(ref.Host) + "$"}
	args := append([]string{"all"}, q.selection()...)
	return append(args, "--module-name=debug", "--args="+string(arg))
}

// passwordResult finds the host's line in the minimal screen output:
//
//	web-01 | SUCCESS => {
//	    "msg": "lemano-password:czNjcmV0:-"
//	}
var passwordResult = regexp.MustCompile(`(?m)^([A-Za-z0-9._@+-]+) \| SUCCESS => \{\r?\n(?:[ \t]*"[A-Za-z_]+": (?:true|false),\r?\n)*[ \t]*"msg": "` + passwordMarker + `([A-Za-z0-9+/=-]*):([A-Za-z0-9+/=-]*)"`)

// Password gives the password of one request. See [Passwords].
func Password(ctx context.Context, req PasswordRequest) ([]byte, error) {
	r := Passwords(ctx, []PasswordRequest{req})[0]
	return r.Secret, r.Err
}

// Passwords gives the passwords of ansible:// references:
// it asks Ansible for the passwords of the inventory host the references
// name, all in one run of Ansible. The references must name the same host,
// configuration file and inventories.
//
// It has Ansible evaluate the host's password variables the way the import
// has it evaluate the connection variables: the debug action, which opens no
// connection, run with the Ansible configuration the reference names (as
// ANSIBLE_CONFIG, from the folder it is in, so that the relative paths in it
// mean what they meant when the reference was made), the caller's
// environment and vault settings otherwise, so that templates are rendered
// and vault values decrypted as Ansible does for its own runs.
//
// Each password lives in memory only, in the returned secret, which the
// caller wipes. Ansible is run so that it records nothing of it (see
// [ansibleEnv]). Nothing Ansible prints is kept or shown: an error says
// what is wrong in words of its own, with the host and the variables of that
// password.
func Passwords(ctx context.Context, reqs []PasswordRequest) []PasswordResult {
	results := make([]PasswordResult, len(reqs))
	if len(reqs) == 0 {
		return results
	}
	ref := reqs[0].Ref
	failAll := func(why func(PasswordPurpose) string) []PasswordResult {
		for i, req := range reqs {
			results[i] = PasswordResult{Err: passwordError(req, why(req.Purpose))}
		}
		return results
	}
	if !ValidAnsibleHost(ref.Host) {
		return failAll(func(PasswordPurpose) string { return "not a host name" })
	}
	if _, err := exec.LookPath(AdHoc); err != nil {
		return failAll(func(PasswordPurpose) string {
			return AdHoc + " was not found on PATH: install ansible-core, or use another kind of password reference (env:, file:, secret://)"
		})
	}
	var env []string
	var dir string
	if ref.Config != "" {
		if info, err := os.Stat(ref.Config); err != nil || info.IsDir() {
			return failAll(func(PasswordPurpose) string {
				return "the Ansible configuration file the reference names does not exist (" + filepath.Base(ref.Config) + "): import the inventory again"
			})
		}
		env, dir = []string{"ANSIBLE_CONFIG=" + ref.Config}, filepath.Dir(ref.Config)
	}
	var login, sudo bool
	for _, req := range reqs {
		login = login || req.Purpose != PurposeSudo
		sudo = sudo || req.Purpose == PurposeSudo
	}

	stderr := cappedBuffer{limit: maxFailureOutput}
	defer func() { clear(stderr.buf.Bytes()) }() // it can quote the inventory
	evalEnvironment, cleanup, err := evalEnv()
	if err != nil {
		return failAll(func(PasswordPurpose) string { return err.Error() })
	}
	defer cleanup()
	out, status, err := executeCapturing(ctx, AdHoc, passwordArgs(ref, login, sudo), append(evalEnvironment, env...), dir, passwordTimeout, maxPasswordOutput, &stderr)
	defer func() { clear(out) }()
	if err == nil && bytes.Contains(out, []byte(maskedPlaceholder)) {
		return failAll(func(PasswordPurpose) string { return ErrMasked.Error() })
	}
	if err != nil {
		var te *timeoutError
		if errors.As(err, &te) {
			return failAll(func(PasswordPurpose) string {
				return fmt.Sprintf("Ansible did not answer in %s; for an inventory that takes long to read, use another kind of password reference", passwordTimeout)
			})
		}
		return failAll(func(PasswordPurpose) string { return err.Error() })
	}

	for _, m := range passwordResult.FindAllSubmatch(out, -1) {
		if !bytes.Equal(m[1], []byte(ref.Host)) {
			continue
		}
		for i, req := range reqs {
			field := m[2]
			if req.Purpose == PurposeSudo {
				field = m[3]
			}
			results[i] = decodePassword(req, field)
		}
		return results
	}
	why := whyNoPassword(out, stderr.buf.Bytes(), status)
	return failAll(func(PasswordPurpose) string { return why })
}

// passwordError is the error of a request that could not be answered.
// lemano names the password before it ("login password: lemano-ansible:
// ..."), so the message starts with the host.
func passwordError(req PasswordRequest, reason string) error {
	return fmt.Errorf("host %s, from Ansible (%s): %s",
		req.Ref.Host, strings.Join(PasswordVars(req.Purpose), ", "), reason)
}

// decodePassword turns the base64 Ansible printed into a secret.
func decodePassword(req PasswordRequest, field []byte) PasswordResult {
	fail := func(reason string) PasswordResult {
		return PasswordResult{Err: passwordError(req, reason)}
	}
	if bytes.Equal(field, []byte("-")) {
		return fail("the inventory sets none of these variables for it, or sets them empty")
	}
	pw := make([]byte, base64.StdEncoding.DecodedLen(len(field)))
	n, err := base64.StdEncoding.Decode(pw, field)
	pw = pw[:n]
	if err != nil || n == 0 {
		clear(pw)
		return fail("Ansible's answer could not be read")
	}
	if bytes.Contains(pw, []byte(maskedPlaceholder)) {
		clear(pw)
		return fail(ErrMasked.Error())
	}
	if bytes.ContainsAny(pw, "\r\n\x00") {
		clear(pw)
		return fail("the password is not a single line, which a password prompt cannot be given")
	}
	return PasswordResult{Secret: pw}
}

// maxFailureOutput bounds the error output kept to tell why Ansible gave
// no password.
const maxFailureOutput = 64 << 10

// whyNoPassword names what went wrong from the marks Ansible's messages
// have, in words of its own: what Ansible printed can quote the inventory,
// passwords included, and is never shown.
func whyNoPassword(stdout, stderr []byte, status int) string {
	has := func(s string) bool { return bytes.Contains(stdout, []byte(s)) || bytes.Contains(stderr, []byte(s)) }
	switch {
	case has("vault password file"):
		return "Ansible cannot use the vault password file its configuration names (it is missing, unreadable or a folder)"
	case has("no vault secrets found"):
		return "its value is vault-encrypted and Ansible has no vault password (set vault_password_file in ansible.cfg or ANSIBLE_VAULT_PASSWORD_FILE, as for your own runs; " +
			"lemano ansible discover, revert and end-trial also take --vault-password-file, --vault-id and --ask-vault-pass)"
	case has("Decryption failed"):
		return "its value is vault-encrypted and the vault password Ansible has does not decrypt it"
	case has("is undefined"):
		return "the inventory uses a variable it does not define"
	case has("leaves us with no hosts"), has("Could not match supplied host pattern"):
		return "Ansible finds no such host in the inventory (is the inventory the one the reference names?)"
	}
	return fmt.Sprintf("Ansible gave no answer (exit status %d); run it by hand with the same inventory to see why", status)
}

// VaultHint says where a vault password is given, for the commands that
// read an inventory: the options of lemano ansible, and the settings that
// plain lemano commands (a timer, say) take from Ansible's configuration.
const VaultHint = "give --vault-password-file FILE, --vault-id or --ask-vault-pass (-J) to lemano ansible; " +
	"a later lemano discover or a timer needs vault_password_file in ansible.cfg or ANSIBLE_VAULT_PASSWORD_FILE"

// vaultProblem names, in words of its own, a vault password problem that
// the error output of an Ansible command shows; it is empty for any other
// output. What Ansible printed is never shown: it can quote the inventory.
func vaultProblem(stderr []byte) string {
	switch {
	case bytes.Contains(stderr, []byte("no vault secrets found")):
		return "the inventory has vault-encrypted values and Ansible has no vault password: " + VaultHint
	case bytes.Contains(stderr, []byte("Decryption failed")):
		return "the inventory has vault-encrypted values and the vault password Ansible has does not decrypt them"
	}
	return ""
}

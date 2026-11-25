// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import "strings"

// declareSSHKey writes the account, the public key with its comment and
// the options. The text of a forced command and of an environment setting
// is kept, and written unless it looks like a secret.
func declareSSHKey(c *declareContext, id string, st map[string]any) (map[string]any, []string) {
	spec := map[string]any{}
	var notes []string
	if user, _, ok := strings.Cut(id, "/"); ok {
		setIf(spec, "user", user)
	}
	if blob := str(st, "key"); blob != "" {
		spec["key"] = str(st, "type") + " " + blob
	} else {
		notes = append(notes, "key not written: this generation was read before the key was recorded (reading the server again records it)")
	}
	setIf(spec, "comment", str(st, "comment"))
	env := strList(st["environment"])
	var options []any
	commandDone := false
	for _, o := range strList(st["options"]) {
		name, _ := o.(string)
		text, why := name, ""
		switch {
		case name == "command" && !commandDone:
			commandDone = true
			text, why = optionText(c, "command", str(st, "command"))
		case name == "command":
			why = "only the first command of a key is recorded"
		case strings.HasPrefix(strings.ToLower(name), "environment=\""):
			sealed := ""
			if len(env) > 0 {
				sealed, _ = env[0].(string)
				env = env[1:]
			}
			text, why = optionText(c, "environment", sealed)
		}
		if why != "" {
			notes = append(notes, "option "+optionName(name)+" left out: "+why)
			continue
		}
		options = append(options, text)
	}
	setIf(spec, "options", options)
	return spec, notes
}

// optionName is the name of an option of an authorized key, as a note
// says it: the text before its value.
func optionName(option string) string {
	name, _, _ := strings.Cut(option, "=")
	return name
}

// optionText gives an option whose text a record holds only as the keyed
// hash sealed, written as sshd reads it: name="text", with a double quote
// in the text escaped. It returns why it is left out when it cannot be
// written.
func optionText(c *declareContext, name, sealed string) (text, why string) {
	if sealed == "" {
		return "", "its text was not recorded when this generation was read"
	}
	text, why = c.shownOrdinary(sealed)
	if why != "" {
		return "", why
	}
	return name + `="` + strings.ReplaceAll(text, `"`, `\"`) + `"`, ""
}

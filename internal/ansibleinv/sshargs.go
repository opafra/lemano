// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansibleinv

import (
	"errors"
	"strings"
)

// sshOptions is what the import takes from the ssh arguments of a host
// (ansible_ssh_common_args and ansible_ssh_extra_args).
type sshOptions struct {
	// ProxyJump is the value of -J or -o ProxyJump; empty when absent.
	ProxyJump string
	// ProxyCommand is the value of -o ProxyCommand; empty when absent.
	ProxyCommand string
	// NotImported lists the other options, by keyword or flag only, never
	// by value, each with the reason it is not imported.
	NotImported []notImported
}

// notImported is one ssh option the import leaves out.
type notImported struct {
	Option string
	Reason string
}

const (
	reasonUnsupported = "not imported"
	reasonPinning     = "ignored: Lemano always pins and checks host keys itself"
	reasonRepeated    = "ignored: OpenSSH uses the first value given"
	reasonCompetes    = "ignored: OpenSSH uses whichever of ProxyJump and ProxyCommand comes first"
)

// pinningKeywords are the options that would loosen or move the host key
// checks. Lemano pins every host key in its own file and never honours
// them.
var pinningKeywords = map[string]bool{
	"stricthostkeychecking": true,
	"userknownhostsfile":    true,
	"globalknownhostsfile":  true,
	"hostkeyalias":          true,
	"updatehostkeys":        true,
	"verifyhostkeydns":      true,
	"checkhostip":           true,
}

// flagsWithValue are the ssh flags that take a value, in the same word or
// the next one.
const flagsWithValue = "BbcDEeFIiJLlmOoPpQRSWw"

var errArgsSyntax = errors.New("the ssh arguments have an unterminated quote or a trailing backslash")

// parseSSHArgs reads the arguments of ssh as Ansible hands them to it: one
// string, split as a POSIX shell splits words. Of the options it takes
// ProxyJump (-J, -o ProxyJump) and ProxyCommand (-o ProxyCommand); when
// both appear, or one twice, the first wins, as in OpenSSH. Every other
// option is listed by name in NotImported.
//
// Errors never repeat the arguments, which can hold a secret.
func parseSSHArgs(s string) (sshOptions, error) {
	words, err := splitWords(s)
	if err != nil {
		return sshOptions{}, err
	}
	var (
		res   sshOptions
		first string // "jump" or "command": which proxy option came first
	)
	note := func(opt, reason string) {
		res.NotImported = append(res.NotImported, notImported{Option: opt, Reason: reason})
	}
	setProxy := func(kind, value string) {
		switch {
		case first == "":
			first = kind
		case first != kind:
			note(map[string]string{"jump": "ProxyJump", "command": "ProxyCommand"}[kind], reasonCompetes)
			return
		default:
			note(map[string]string{"jump": "ProxyJump", "command": "ProxyCommand"}[kind], reasonRepeated)
			return
		}
		if kind == "jump" {
			res.ProxyJump = value
		} else {
			res.ProxyCommand = value
		}
	}
	handleOption := func(spec string) {
		keyword, value := splitOption(spec)
		switch lower := strings.ToLower(keyword); {
		case lower == "proxyjump" && value != "":
			setProxy("jump", value)
		case lower == "proxycommand" && value != "":
			setProxy("command", value)
		case pinningKeywords[lower]:
			note(safeName(keyword), reasonPinning)
		default:
			note(safeName(keyword), reasonUnsupported)
		}
	}

	for i := 0; i < len(words); i++ {
		w := words[i]
		if len(w) < 2 || w[0] != '-' {
			note("a positional argument", reasonUnsupported)
			continue
		}
		flag, rest := w[1], w[2:]
		if !strings.ContainsRune(flagsWithValue, rune(flag)) {
			note("-"+string(flag), reasonUnsupported) // -C, -q, -4 and the like
			continue
		}
		value := rest
		if value == "" {
			if i+1 >= len(words) {
				return sshOptions{}, errors.New("an ssh option at the end of the arguments has no value")
			}
			i++
			value = words[i]
		}
		switch flag {
		case 'J':
			setProxy("jump", value)
		case 'o':
			handleOption(value)
		default:
			note("-"+string(flag), reasonUnsupported)
		}
	}
	return res, nil
}

// splitOption splits the text of -o as ssh_config reads a line: a keyword,
// then '=' or blanks, then the value, which may be in double quotes.
func splitOption(s string) (keyword, value string) {
	i := strings.IndexAny(s, "= \t")
	if i < 0 {
		return s, ""
	}
	keyword = s[:i]
	value = strings.TrimLeft(s[i:], "= \t")
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	return keyword, strings.TrimSpace(value)
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// safeName returns an option keyword fit to print: letters and digits, at
// most 40 of them; anything else is not a keyword worth naming.
func safeName(s string) string {
	if s == "" || len(s) > 40 {
		return "an unnamed option"
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isAlnum(c) {
			return "an unnamed option"
		}
	}
	return s
}

// splitWords splits s into words as a POSIX shell does, which is how
// Ansible reads these variables: blanks separate words; single quotes keep
// everything; double quotes keep everything but let a backslash escape
// \, ", $ and `; outside quotes a backslash escapes the next character.
// Nothing is expanded.
func splitWords(s string) ([]string, error) {
	var (
		words   []string
		cur     strings.Builder
		inWord  bool
		quote   byte // 0, '\'' or '"'
		escaped bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case escaped:
			escaped = false
			if c == '\n' {
				break // a backslash before a newline continues the line
			}
			if quote == '"' && !strings.ContainsRune("\\\"$`", rune(c)) {
				cur.WriteByte('\\')
			}
			cur.WriteByte(c)
			inWord = true
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '\\':
			escaped = true
		case quote == '"':
			if c == '"' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote, inWord = c, true
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, errArgsSyntax
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"errors"
	"fmt"
	"strings"
)

// ansibleScheme starts a reference to a password that Ansible knows: the
// host of an inventory, named with the inventories to ask. The reference
// holds where the password is asked for, never the password.
const ansibleScheme = "ansible://"

// Limits of an ansible: reference.
const (
	maxAnsibleHost        = 253
	maxAnsibleInventories = 16
	maxAnsibleInventory   = 1024
)

// ValidAnsibleHost reports whether name can stand as the host of an
// ansible: reference: letters, digits and '.', '_', '-', '+' and '@', at
// most 253 characters. Ansible takes a host pattern, in which ':' ',' '!'
// '&' '*' '?' '[' and the like mean something else than a name, and the
// password of one host must never be asked for by a pattern that reaches
// others, so a name with any of those cannot be referenced.
func ValidAnsibleHost(name string) bool {
	if name == "" || len(name) > maxAnsibleHost {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '.', c == '_', c == '-', c == '+', c == '@':
		default:
			return false
		}
	}
	return true
}

// formatAnsibleRef writes host, the Ansible configuration file and the
// inventories as
// ansible://<host>?config=<file>&inventory=<source>&inventory=<source>,
// the paths percent-encoded; without any of them there is no query.
func formatAnsibleRef(host, config string, inventories []string) string {
	var sb strings.Builder
	sb.WriteString(ansibleScheme)
	sb.WriteString(host)
	sep := byte('?')
	if config != "" {
		sb.WriteByte(sep)
		sep = '&'
		sb.WriteString("config=")
		sb.WriteString(escapeInventory(config))
	}
	for _, inv := range inventories {
		sb.WriteByte(sep)
		sep = '&'
		sb.WriteString("inventory=")
		sb.WriteString(escapeInventory(inv))
	}
	return sb.String()
}

const hexDigits = "0123456789ABCDEF"

// escapeInventory percent-encodes everything but letters, digits and the
// characters of a path that need no encoding in a query.
func escapeInventory(s string) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			sb.WriteByte(c)
		case strings.IndexByte("-._~/:,@", c) >= 0:
			sb.WriteByte(c)
		default:
			sb.WriteByte('%')
			sb.WriteByte(hexDigits[c>>4])
			sb.WriteByte(hexDigits[c&15])
		}
	}
	return sb.String()
}

// errAnsibleSyntax never repeats what it rejects.
var errAnsibleSyntax = errors.New("password ansible: needs ansible://<inventory host name>, optionally followed by ?config=<file> and an inventory=<source> for each inventory to ask (paths, percent-encoded where needed)")

// parseAnsibleRef parses the part of a reference after "ansible://".
// Errors never repeat the input.
func parseAnsibleRef(rest string) (SecretRef, error) {
	host, query, hasQuery := strings.Cut(rest, "?")
	if !ValidAnsibleHost(host) {
		return SecretRef{}, errors.New("password ansible: the host name is empty, longer than 253 characters, or has characters other than letters, digits and . _ - + @ (Ansible would take it for a pattern)")
	}
	ref := SecretRef{Kind: SecretAnsible, Value: host}
	if !hasQuery {
		return ref, nil
	}
	for _, part := range strings.Split(query, "&") {
		if value, ok := strings.CutPrefix(part, "config="); ok {
			cfg, err := unescapeInventory(value)
			if err != nil {
				return SecretRef{}, err
			}
			if cfg == "" || len(cfg) > maxAnsibleInventory || strings.ContainsFunc(cfg, isControl) {
				return SecretRef{}, fmt.Errorf("password ansible: the configuration file is empty, longer than %d characters, or has a control character", maxAnsibleInventory)
			}
			if strings.HasPrefix(cfg, "~") {
				return SecretRef{}, errors.New("password ansible: the configuration file is a path, not a ~ path")
			}
			if ref.Config != "" {
				return SecretRef{}, errors.New("password ansible: config= is given more than once")
			}
			ref.Config = cfg
			continue
		}
		value, ok := strings.CutPrefix(part, "inventory=")
		if !ok {
			return SecretRef{}, errAnsibleSyntax
		}
		inv, err := unescapeInventory(value)
		if err != nil {
			return SecretRef{}, err
		}
		if inv == "" || len(inv) > maxAnsibleInventory || strings.ContainsFunc(inv, isControl) {
			return SecretRef{}, fmt.Errorf("password ansible: an inventory is empty, longer than %d characters, or has a control character", maxAnsibleInventory)
		}
		ref.Inventories = append(ref.Inventories, inv)
		if len(ref.Inventories) > maxAnsibleInventories {
			return SecretRef{}, fmt.Errorf("password ansible: at most %d inventories", maxAnsibleInventories)
		}
	}
	return ref, nil
}

// unescapeInventory reverses escapeInventory; '+' is itself.
func unescapeInventory(s string) (string, error) {
	if !strings.Contains(s, "%") {
		return s, nil
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b = append(b, s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", errBadEscape
		}
		hi, okHi := unhex(s[i+1])
		lo, okLo := unhex(s[i+2])
		if !okHi || !okLo {
			return "", errBadEscape
		}
		b = append(b, hi<<4|lo)
		i += 2
	}
	return string(b), nil
}

var errBadEscape = errors.New("password ansible: an inventory has a '%' that is not followed by two hexadecimal digits")

func unhex(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

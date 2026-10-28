// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Scheme starts a reference to a password that Ansible knows: the host of
// an inventory, named with the inventories to ask. The reference holds
// where the password is asked for, never the password. Lemano's core
// treats it as any reference of an outside scheme; this program, the
// credential helper of the scheme, is the only reader of its parts.
const Scheme = "ansible"

// prefix starts every reference of the scheme.
const prefix = Scheme + "://"

// Limits of an ansible: reference.
const (
	maxAnsibleHost        = 253
	maxAnsibleInventories = 16
	maxAnsibleInventory   = 1024
)

// Ref is a parsed ansible: reference.
type Ref struct {
	// Host is the inventory host name.
	Host string
	// Inventories are the sources Ansible is asked about the host, as
	// ansible-inventory -i takes them. Empty means Ansible's own default.
	Inventories []string
	// Config is the Ansible configuration file that was in effect when
	// the reference was made, passed to Ansible as ANSIBLE_CONFIG. Empty
	// means none was.
	Config string
}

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

// String writes host, the Ansible configuration file and the inventories
// as
// ansible://<host>?config=<file>&inventory=<source>&inventory=<source>,
// the paths percent-encoded; without any of them there is no query.
func (r Ref) String() string {
	var sb strings.Builder
	sb.WriteString(prefix)
	sb.WriteString(r.Host)
	sep := byte('?')
	if r.Config != "" {
		sb.WriteByte(sep)
		sep = '&'
		sb.WriteString("config=")
		sb.WriteString(escapeInventory(r.Config))
	}
	for _, inv := range r.Inventories {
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

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

// errAnsibleSyntax never repeats what it rejects.
var errAnsibleSyntax = errors.New("password ansible: needs ansible://<inventory host name>, optionally followed by ?config=<file> and an inventory=<source> for each inventory to ask (paths, percent-encoded where needed)")

// ParseRef parses a whole reference of the ansible scheme. Errors never
// repeat the input.
func ParseRef(whole string) (Ref, error) {
	rest, ok := strings.CutPrefix(whole, prefix)
	if !ok {
		return Ref{}, errAnsibleSyntax
	}
	host, query, hasQuery := strings.Cut(rest, "?")
	if !ValidAnsibleHost(host) {
		return Ref{}, errors.New("password ansible: the host name is empty, longer than 253 characters, or has characters other than letters, digits and . _ - + @ (Ansible would take it for a pattern)")
	}
	ref := Ref{Host: host}
	if !hasQuery {
		return ref, nil
	}
	for _, part := range strings.Split(query, "&") {
		if value, ok := strings.CutPrefix(part, "config="); ok {
			cfg, err := unescapeInventory(value)
			if err != nil {
				return Ref{}, err
			}
			if cfg == "" || len(cfg) > maxAnsibleInventory || strings.ContainsFunc(cfg, isControl) {
				return Ref{}, fmt.Errorf("password ansible: the configuration file is empty, longer than %d characters, or has a control character", maxAnsibleInventory)
			}
			if strings.HasPrefix(cfg, "~") {
				return Ref{}, errors.New("password ansible: the configuration file is a path, not a ~ path")
			}
			if ref.Config != "" {
				return Ref{}, errors.New("password ansible: config= is given more than once")
			}
			ref.Config = cfg
			continue
		}
		value, ok := strings.CutPrefix(part, "inventory=")
		if !ok {
			return Ref{}, errAnsibleSyntax
		}
		inv, err := unescapeInventory(value)
		if err != nil {
			return Ref{}, err
		}
		if inv == "" || len(inv) > maxAnsibleInventory || strings.ContainsFunc(inv, isControl) {
			return Ref{}, fmt.Errorf("password ansible: an inventory is empty, longer than %d characters, or has a control character", maxAnsibleInventory)
		}
		ref.Inventories = append(ref.Inventories, inv)
		if len(ref.Inventories) > maxAnsibleInventories {
			return Ref{}, fmt.Errorf("password ansible: at most %d inventories", maxAnsibleInventories)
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

// Resolve returns the reference with its relative paths (the inventories
// and the configuration file) read against dir, the folder of the target
// file that holds it, as a file: path of a target file is. An empty dir
// leaves them as they are.
func (r Ref) Resolve(dir string) Ref {
	out := Ref{Host: r.Host, Config: r.Config, Inventories: inventoriesFrom(dir, r.Inventories)}
	if dir != "" && out.Config != "" && !filepath.IsAbs(out.Config) {
		out.Config = filepath.Join(dir, filepath.FromSlash(out.Config))
	}
	return out
}

// inventoriesFrom makes the relative paths among the inventories of a
// reference relative to dir, the target file's directory, as a file: path
// is. A source that is not a plain relative path is left as it is: an
// absolute path, a ~ path (Ansible expands it), or a host list (it has a
// comma).
func inventoriesFrom(dir string, inventories []string) []string {
	out := make([]string, len(inventories))
	for i, inv := range inventories {
		out[i] = inv
		if dir != "" && !filepath.IsAbs(inv) && !strings.HasPrefix(inv, "~") && !strings.Contains(inv, ",") {
			out[i] = filepath.Join(dir, filepath.FromSlash(inv))
		}
	}
	return out
}

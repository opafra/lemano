// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package sshconfig

import (
	"crypto/sha1" //nolint:gosec // OpenSSH defines the %C token as a SHA-1 hash; it names a file, it protects nothing
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// tokens are the values of the percent tokens of ssh_config(5) that
// IdentityFile and IdentityAgent accept.
type tokens struct {
	home      string // %d, and ~
	localUser string // %u
	uid       int    // %i
	localHost string // %l, with its domain; %L is its first label
	host      string // %h, the host name after HostName
	original  string // %n and %k, the host as given
	port      int    // %p
	user      string // %r
	jump      string // %j
}

// expandPath expands the leading ~, the percent tokens and ${NAME}
// environment variables in a path from the ssh configuration, as ssh does
// for IdentityFile and IdentityAgent. An unknown token, a ~user form or an
// unset variable is an error: ssh itself refuses them.
func expandPath(p string, tk tokens, lookupEnv func(string) (string, bool)) (string, error) {
	switch {
	case p == "~":
		p = tk.home
	case strings.HasPrefix(p, "~/"):
		p = filepath.Join(tk.home, p[2:])
	case strings.HasPrefix(p, "~"):
		return "", fmt.Errorf("%q: only ~ for your own home directory is supported", p)
	}
	p, err := expandEnv(p, lookupEnv)
	if err != nil {
		return "", err
	}
	return expandTokens(p, tk)
}

// expandEnv replaces ${NAME} with the variable's value.
func expandEnv(s string, lookupEnv func(string) (string, bool)) (string, error) {
	var b strings.Builder
	for {
		i := strings.Index(s, "${")
		if i < 0 {
			b.WriteString(s)
			return b.String(), nil
		}
		end := strings.IndexByte(s[i:], '}')
		if end < 0 {
			return "", fmt.Errorf("unclosed ${ in %q", s)
		}
		name := s[i+2 : i+end]
		v, ok := lookupEnv(name)
		if !ok {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}
		b.WriteString(s[:i])
		b.WriteString(v)
		s = s[i+end+1:]
	}
}

// expandTokens replaces the percent tokens ssh_config(5) lists for
// IdentityFile and IdentityAgent: %%, %C, %d, %h, %i, %j, %k, %L, %l, %n,
// %p, %r and %u.
func expandTokens(s string, tk tokens) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 == len(s) {
			return "", fmt.Errorf("%q ends with a lone %%", s)
		}
		i++
		switch s[i] {
		case '%':
			b.WriteByte('%')
		case 'C':
			b.WriteString(tk.connectionHash())
		case 'd':
			b.WriteString(tk.home)
		case 'h':
			b.WriteString(tk.host)
		case 'i':
			b.WriteString(strconv.Itoa(tk.uid))
		case 'j':
			b.WriteString(tk.jump)
		case 'k', 'n':
			b.WriteString(tk.original)
		case 'L':
			short, _, _ := strings.Cut(tk.localHost, ".")
			b.WriteString(short)
		case 'l':
			b.WriteString(tk.localHost)
		case 'p':
			b.WriteString(strconv.Itoa(tk.port))
		case 'r':
			b.WriteString(tk.user)
		case 'u':
			b.WriteString(tk.localUser)
		default:
			return "", fmt.Errorf("unknown token %%%c in %q", s[i], s)
		}
	}
	return b.String(), nil
}

// connectionHash is %C: the SHA-1 of %l%h%p%r%j, in hex.
func (tk tokens) connectionHash() string {
	sum := sha1.Sum([]byte(tk.localHost + tk.host + strconv.Itoa(tk.port) + tk.user + tk.jump)) //nolint:gosec // see the import
	return hex.EncodeToString(sum[:])
}

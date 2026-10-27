// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package targets

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// ProxyJumpNone is the value of proxyJump that turns a jump host off.
const ProxyJumpNone = "none"

// MaxJumpHops is the most hops a proxyJump may name. A chain longer than
// this is a mistake, and each hop is a connection to open and a host key
// to pin.
const MaxJumpHops = 8

// JumpHop is one hop of a proxyJump.
type JumpHop struct {
	// User is the login on the hop; empty when the hop does not name one.
	User string
	// Host is a host name or an IP address, without brackets.
	Host string
	// Port is the hop's SSH port; 0 when the hop does not name one.
	Port int
}

// String returns the hop in the form [ParseProxyJump] accepts.
func (h JumpHop) String() string {
	var sb strings.Builder
	if h.User != "" {
		sb.WriteString(h.User)
		sb.WriteByte('@')
	}
	if strings.Contains(h.Host, ":") {
		sb.WriteString("[" + h.Host + "]")
	} else {
		sb.WriteString(h.Host)
	}
	if h.Port != 0 {
		sb.WriteString(":" + strconv.Itoa(h.Port))
	}
	return sb.String()
}

// ParseProxyJump splits a proxyJump value, OpenSSH's ProxyJump syntax: hops
// separated by commas, each [user@]host[:port] (an IPv6 address in square
// brackets) or an ssh:// URI of that form. "none" gives no hops and no
// error. The error says which hop is wrong and why, and never repeats the
// value.
func ParseProxyJump(s string) ([]JumpHop, error) {
	if s == ProxyJumpNone {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) > MaxJumpHops {
		return nil, fmt.Errorf("more than %d jump hosts", MaxJumpHops)
	}
	hops := make([]JumpHop, 0, len(parts))
	for i, part := range parts {
		hop, err := parseHop(part)
		if err != nil {
			return nil, fmt.Errorf("jump host %d: %w", i+1, err)
		}
		hops = append(hops, hop)
	}
	return hops, nil
}

func parseHop(s string) (JumpHop, error) {
	s = strings.TrimPrefix(s, "ssh://")
	if s == "" {
		return JumpHop{}, errors.New("is empty")
	}
	if strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '/' }) {
		return JumpHop{}, errors.New("contains a space, a control character or '/'")
	}
	var hop JumpHop
	if user, rest, ok := strings.Cut(s, "@"); ok {
		if !validJumpUser(user) {
			return JumpHop{}, errors.New("the user must be printable characters other than space, '@', ',', '/', ':', '[' and ']', and not start with '-'")
		}
		hop.User = user
		s = rest
	}
	host, port, err := splitJumpHostPort(s)
	if err != nil {
		return JumpHop{}, err
	}
	if !validJumpHost(host) {
		return JumpHop{}, errors.New("the host must be a name of letters, digits, '.', '_' and '-' starting with a letter or digit, or an IP address")
	}
	hop.Host = host
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return JumpHop{}, errors.New("the port must be a number from 1 to 65535")
		}
		hop.Port = n
	}
	return hop, nil
}

// splitJumpHostPort splits host[:port], where an IPv6 host is in brackets.
func splitJumpHostPort(s string) (host, port string, err error) {
	if strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end < 0 {
			return "", "", errors.New("has a '[' without a ']'")
		}
		host = s[1:end]
		rest := s[end+1:]
		switch {
		case rest == "":
		case strings.HasPrefix(rest, ":") && len(rest) > 1:
			port = rest[1:]
		default:
			return "", "", errors.New("has text after the ']' that is not :port")
		}
		if net.ParseIP(host) == nil || !strings.Contains(host, ":") {
			return "", "", errors.New("the text in brackets is not an IPv6 address")
		}
		return host, port, nil
	}
	if strings.Count(s, ":") > 1 {
		return "", "", errors.New("an IPv6 address must be in square brackets")
	}
	host, port, hasPort := strings.Cut(s, ":")
	if hasPort && port == "" {
		return "", "", errors.New("has ':' without a port")
	}
	return host, port, nil
}

// validJumpUser accepts the logins real systems have (a domain user, a
// user with a '+' or a '%'), and refuses what would change the structure of
// the value or be read as an option.
func validJumpUser(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f || strings.ContainsRune("@,/:[]", rune(s[i])) {
			return false
		}
	}
	return true
}

func validJumpHost(s string) bool {
	if net.ParseIP(s) != nil {
		return true
	}
	if s == "" || len(s) > 253 || !isAlnumByte(s[0]) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isAlnumByte(s[i]) && !strings.ContainsRune("._-", rune(s[i])) {
			return false
		}
	}
	return true
}

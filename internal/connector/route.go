// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxJumps is the most jump hosts a route may have. A longer chain is
// almost certainly a loop in the ssh configuration.
const MaxJumps = 10

// NoProxy is the value of ProxyJump or ProxyCommand that turns it off, as
// in OpenSSH's configuration.
const NoProxy = "none"

// Hop is one jump host on the way to a target: an SSH server the
// connection goes through. Its host key is pinned like a target's.
type Hop struct {
	// Name is the hop as the jump host list names it, for messages.
	Name string
	// Host is a host name or an IP address.
	Host string
	// Port is the SSH port; 0 means [DefaultPort].
	Port int
	// User is the login; empty means the local user name, as for ssh.
	User string
	// IdentityFiles are private or public key files to authenticate
	// with, in order.
	IdentityFiles []string
	// DefaultIdentityFiles reports that IdentityFiles are OpenSSH's
	// default files, none being configured: those missing are skipped
	// without a word.
	DefaultIdentityFiles bool
	// IdentityAgent is the SSH agent's socket: empty means SSH_AUTH_SOCK,
	// [NoProxy] means no agent.
	IdentityAgent string
	// IdentitiesOnly limits the agent's keys to those of IdentityFiles.
	IdentitiesOnly bool
	// ProxyCommand reaches the hop through a local command. Only the
	// first hop of a route may have one: the others are reached through
	// the hop before them.
	ProxyCommand string
	// ConnectTimeout, when not zero, shortens the target's connect
	// timeout for this hop.
	ConnectTimeout time.Duration
}

// Address returns the hop's host and port in host:port form, lowercased
// as [Target.Address] is: it is the hop's key in known_hosts.
func (h Hop) Address() string {
	port := h.Port
	if port == 0 {
		port = DefaultPort
	}
	return net.JoinHostPort(strings.ToLower(h.Host), strconv.Itoa(port))
}

// Login returns the user the connector logs in to the hop as: when
// neither the jump host list nor the ssh configuration names one, the
// local user name, as ssh does for a jump host. A target's own default
// is [DefaultUser] instead.
func (h Hop) Login() string {
	if h.User == "" {
		return LocalUser()
	}
	return h.User
}

// LocalUser returns the name of the user running Lemano, or
// [DefaultUser] when it cannot be found.
var LocalUser = sync.OnceValue(func() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	for _, v := range []string{"USER", "LOGNAME"} {
		if name := os.Getenv(v); name != "" {
			return name
		}
	}
	return DefaultUser
})

func (h Hop) validate() error {
	if err := validateHost(h.Host); err != nil {
		return err
	}
	if h.Port < 0 || h.Port > 65535 {
		return fmt.Errorf("port %d out of range", h.Port)
	}
	if err := validateUser(h.Login()); err != nil {
		return err
	}
	if h.ConnectTimeout < 0 {
		return errors.New("connect timeout is negative")
	}
	return validatePaths(h.IdentityFiles)
}

// Hop returns the target as the last hop of its own route: the endpoint
// a connector authenticates to. Its user is the target's login.
func (t Target) Hop() Hop {
	return Hop{
		Name: t.Name, Host: t.Host, Port: t.Port, User: t.Login(),
		IdentityFiles: t.IdentityFiles, DefaultIdentityFiles: t.DefaultIdentityFiles,
		IdentityAgent: t.IdentityAgent, IdentitiesOnly: t.IdentitiesOnly,
		ProxyCommand: proxyCommand(t.ProxyCommand),
	}
}

// Route returns the jump hosts to go through before the target: Jumps,
// or ProxyJump read on its own when no resolver filled Jumps.
func (t Target) Route() ([]Hop, error) {
	if len(t.Jumps) > 0 {
		return t.Jumps, nil
	}
	return ParseProxyJump(t.ProxyJump)
}

// proxyCommand returns cmd, or "" when it is empty or turns the option
// off.
func proxyCommand(cmd string) string {
	if strings.TrimSpace(cmd) == NoProxy {
		return ""
	}
	return cmd
}

// ParseProxyJump reads a jump host list in OpenSSH's ProxyJump syntax:
// [user@]host[:port] entries separated by commas, reached in order. An
// IPv6 address with a port is written in brackets, [2001:db8::1]:22.
// Empty and "none" mean no jump host.
func ParseProxyJump(s string) ([]Hop, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == NoProxy {
		return nil, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) > MaxJumps {
		return nil, fmt.Errorf("proxy jump lists %d jump hosts; at most %d are allowed", len(parts), MaxJumps)
	}
	hops := make([]Hop, 0, len(parts))
	for _, p := range parts {
		h, err := ParseJumpHost(p)
		if err != nil {
			return nil, err
		}
		hops = append(hops, h)
	}
	return hops, nil
}

// ParseJumpHost reads one [user@]host[:port] entry of a jump host list.
func ParseJumpHost(entry string) (Hop, error) {
	e := strings.TrimSpace(entry)
	e = strings.TrimPrefix(e, "ssh://")
	h := Hop{Name: e}
	if e == "" {
		return Hop{}, errors.New("proxy jump has an empty jump host")
	}
	if i := strings.LastIndex(e, "@"); i >= 0 {
		h.User, e = e[:i], e[i+1:]
		if h.User == "" {
			return Hop{}, fmt.Errorf("jump host %q has an empty user", entry)
		}
	}
	host, port := e, ""
	switch {
	case strings.HasPrefix(e, "["):
		end := strings.Index(e, "]")
		if end < 0 {
			return Hop{}, fmt.Errorf("jump host %q has an unclosed '['", entry)
		}
		host, port = e[1:end], strings.TrimPrefix(e[end+1:], ":")
		if e[end+1:] != "" && !strings.HasPrefix(e[end+1:], ":") {
			return Hop{}, fmt.Errorf("jump host %q: unexpected text after ']'", entry)
		}
	case strings.Count(e, ":") == 1:
		host, port, _ = strings.Cut(e, ":")
	}
	h.Host = host
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return Hop{}, fmt.Errorf("jump host %q has an invalid port", entry)
		}
		h.Port = n
	}
	if err := h.validate(); err != nil {
		return Hop{}, fmt.Errorf("jump host %q: %w", entry, err)
	}
	return h, nil
}

// validateRoute checks the jump hosts and the proxy commands of a target:
// a proxy command can only start a route.
func (t Target) validateRoute() error {
	if proxyCommand(t.ProxyCommand) != "" && strings.TrimSpace(t.ProxyJump) != "" && strings.TrimSpace(t.ProxyJump) != NoProxy {
		return errors.New("proxy jump and proxy command cannot both be set")
	}
	hops, err := t.Route()
	if err != nil {
		return err
	}
	if len(hops) > MaxJumps {
		return fmt.Errorf("route has %d jump hosts; at most %d are allowed", len(hops), MaxJumps)
	}
	if len(hops) > 0 && proxyCommand(t.ProxyCommand) != "" {
		return errors.New("a target reached through jump hosts cannot have its own proxy command")
	}
	for i, h := range hops {
		if err := h.validate(); err != nil {
			return fmt.Errorf("jump host %s: %w", h.Address(), err)
		}
		if i > 0 && proxyCommand(h.ProxyCommand) != "" {
			return fmt.Errorf("jump host %s: only the first jump host can be reached through a proxy command", h.Address())
		}
	}
	if err := validatePaths(t.IdentityFiles); err != nil {
		return err
	}
	return nil
}

func validatePaths(paths []string) error {
	for _, p := range paths {
		if p == "" || strings.ContainsFunc(p, isControl) {
			return errors.New("identity file path is empty or has control characters")
		}
	}
	return nil
}

// JumpHostError reports a failure at a jump host rather than at the
// target itself. It wraps the error of that hop, so the error classes
// ([ErrHostKeyUnknown], [ErrUnreachable], ...) still match.
type JumpHostError struct {
	// Address is the hop's host:port, its key in known_hosts.
	Address string
	// Index is the hop's position, from 1; Count the number of hops.
	Index, Count int
	// Err is the hop's error.
	Err error
}

func (e *JumpHostError) Error() string {
	return fmt.Sprintf("jump host %s (%d of %d): %v", e.Address, e.Index, e.Count, e.Err)
}

// Unwrap returns the hop's error.
func (e *JumpHostError) Unwrap() error { return e.Err }

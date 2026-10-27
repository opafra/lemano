// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// SSHConfigState says whether the user's ssh configuration was read for a
// target.
type SSHConfigState string

const (
	// SSHConfigRead means the settings were resolved with the local ssh client.
	SSHConfigRead SSHConfigState = "read"
	// SSHConfigOff means resolution is turned off, for the target or for the
	// whole run.
	SSHConfigOff SSHConfigState = "off"
	// SSHConfigUnavailable means resolution is on, but the local ssh client is
	// missing or cannot print its configuration. The target uses its own
	// file's settings only.
	SSHConfigUnavailable SSHConfigState = "unavailable"
)

// Source says where a connection setting in effect came from.
type Source string

const (
	// SourceTarget means the target file states it.
	SourceTarget Source = "target"
	// SourceSSHConfig means the user's ssh configuration sets it.
	SourceSSHConfig Source = "sshConfig"
	// SourceDefault means neither does, and Lemano's default applies.
	SourceDefault Source = "default"
)

// The settings a [Resolution] reports the source of.
const (
	SettingHost           = "host"
	SettingPort           = "port"
	SettingUser           = "user"
	SettingIdentityFile   = "identityFile"
	SettingIdentityAgent  = "identityAgent"
	SettingProxyJump      = "proxyJump"
	SettingProxyCommand   = "proxyCommand"
	SettingConnectTimeout = "connectTimeout"
)

// Resolution describes how a target's connection settings were resolved.
// It holds no secret and never a proxy command.
type Resolution struct {
	// SSHConfig says whether the user's ssh configuration was read.
	SSHConfig SSHConfigState
	// Reason says why it was not read, in words safe to show.
	Reason string
	// Sources gives the origin of each setting in effect, keyed by the
	// Setting constants. A setting without an entry is not in effect.
	Sources map[string]Source
	// Notes are things the resolution ignored, such as an identity file
	// naming an unset environment variable, in words safe to show.
	Notes []string
}

// ErrSSHConfig means the user's ssh configuration could not be applied to
// a target: the local ssh client rejected it or did not answer in time.
var ErrSSHConfig = errors.New("ssh configuration unusable")

// SSHConfigError reports that the local ssh client could not resolve a
// target's settings. Nothing is connected then: a guess could reach
// another host. It matches [ErrSSHConfig].
type SSHConfigError struct {
	// Host is the host it was asked about.
	Host string
	// ExitStatus is the ssh client's exit status, or -1 when it did not
	// exit on its own.
	ExitStatus int
	// Stderr is the start of what it wrote to standard error, escaped.
	Stderr string
	// Err is the underlying error, if any.
	Err error
}

func (e *SSHConfigError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "resolve %s with ssh -G", e.Host)
	if e.Err != nil {
		fmt.Fprintf(&b, ": %v", e.Err)
	}
	if e.ExitStatus >= 0 {
		fmt.Fprintf(&b, ": exit status %d", e.ExitStatus)
	}
	if e.Stderr != "" {
		fmt.Fprintf(&b, ": %s", e.Stderr)
	}
	return b.String()
}

// Unwrap returns the underlying error.
func (e *SSHConfigError) Unwrap() error { return e.Err }

// Is reports whether target is [ErrSSHConfig].
func (e *SSHConfigError) Is(target error) bool { return target == ErrSSHConfig }

// ProxyCommandError reports a proxy command that ended or failed before
// the SSH connection through it was made. It carries the command's exit
// status and the start of its standard error, never the command itself,
// which may hold anything. It matches [ErrUnreachable].
type ProxyCommandError struct {
	// Address is the host:port the command was to reach.
	Address string
	// ExitStatus is the command's exit status; -1 when a signal ended it
	// or it could not be started.
	ExitStatus int
	// Stderr is the start of its standard error, escaped.
	Stderr string
	// Err is the underlying error, if any.
	Err error
}

func (e *ProxyCommandError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "proxy command for %s", e.Address)
	switch {
	case e.Err != nil:
		fmt.Fprintf(&b, ": %v", e.Err)
	case e.ExitStatus >= 0:
		fmt.Fprintf(&b, " exited with status %d", e.ExitStatus)
	default:
		b.WriteString(" was killed by a signal")
	}
	if e.Stderr != "" {
		fmt.Fprintf(&b, "; stderr: %s", e.Stderr)
	} else {
		b.WriteString("; no output on stderr")
	}
	return b.String()
}

// Unwrap returns the underlying error.
func (e *ProxyCommandError) Unwrap() error { return e.Err }

// Is reports whether target is [ErrUnreachable].
func (e *ProxyCommandError) Is(target error) bool { return target == ErrUnreachable }

// MaxDiagnostic is how much of a local command's standard error goes into
// an error message.
const MaxDiagnostic = 512

// EscapeDiagnostic turns the standard error of a local command into one
// line safe to print: at most [MaxDiagnostic] bytes, trailing space
// removed, control characters and invalid UTF-8 escaped, so a terminal
// never interprets what a command wrote.
func EscapeDiagnostic(b []byte) string {
	s := strings.TrimSpace(string(b))
	truncated := false
	if len(s) > MaxDiagnostic {
		s, truncated = s[:MaxDiagnostic], true
	}
	var out strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size <= 1:
			if len(s) < utf8.UTFMax && truncated {
				// A character cut by the limit.
				s = ""
				continue
			}
			fmt.Fprintf(&out, `\x%02x`, s[0])
		case r == '\n':
			out.WriteString(" | ")
		case r == '\\':
			out.WriteString(`\\`)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			fmt.Fprintf(&out, `\x%02x`, r)
		default:
			out.WriteRune(r)
		}
		s = s[size:]
	}
	if truncated {
		out.WriteString("...")
	}
	return out.String()
}

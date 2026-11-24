// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Error classes. Match them with [errors.Is]; use [errors.As] with the
// error types below for the details.
var (
	// ErrHostKeyUnknown means the target's host key is not pinned.
	ErrHostKeyUnknown = errors.New("host key unknown")
	// ErrHostKeyChanged means the target presented a key other than the
	// pinned one.
	ErrHostKeyChanged = errors.New("host key changed")
	// ErrHostKeyUnexpected means a host key is not one the target's
	// settings say to expect.
	ErrHostKeyUnexpected = errors.New("host key not expected")
	// ErrAuth means the target refused every credential offered.
	ErrAuth = errors.New("authentication failed")
	// ErrCredential means the credential reference could not be turned
	// into a usable key.
	ErrCredential = errors.New("credential unusable")
	// ErrUnreachable means no SSH connection could be established. A
	// connect timeout also matches it.
	ErrUnreachable = errors.New("target unreachable")
	// ErrTimeout means a connect, command or pass timeout ran out.
	ErrTimeout = errors.New("timeout")
	// ErrSudoNotPermitted means sudo -n was required and refused.
	ErrSudoNotPermitted = errors.New("sudo not permitted")
	// ErrSudoPassword means sudo refused the sudo password.
	ErrSudoPassword = errors.New("sudo password refused")
)

// SudoPasswordError reports that sudo refused the password given to it,
// or that sudo failed before running the script. It never holds the
// password. It matches [ErrSudoPassword].
type SudoPasswordError struct {
	// Address is the target's host:port; User the login.
	Address, User string
	// Reason says what happened, in words safe to show.
	Reason string
}

func (e *SudoPasswordError) Error() string {
	return fmt.Sprintf("sudo on %s as %s: %s", e.Address, e.User, e.Reason)
}

// Is reports whether target is [ErrSudoPassword].
func (e *SudoPasswordError) Is(target error) bool { return target == ErrSudoPassword }

// UnknownHostKeyError reports a host key that is not pinned. It matches
// [ErrHostKeyUnknown].
type UnknownHostKeyError struct {
	// Address is the target's host:port.
	Address string
	// Presented is the key the target presented.
	Presented HostKey
	// KnownHosts is the known hosts file that was searched.
	KnownHosts string
}

func (e *UnknownHostKeyError) Error() string {
	return fmt.Sprintf("host key for %s is not pinned in %s: presented %s", e.Address, e.KnownHosts, e.Presented)
}

// Is reports whether target is [ErrHostKeyUnknown].
func (e *UnknownHostKeyError) Is(target error) bool { return target == ErrHostKeyUnknown }

// ChangedHostKeyError reports a host key that differs from the pinned
// one. It is always refused. It matches [ErrHostKeyChanged].
type ChangedHostKeyError struct {
	// Address is the target's host:port.
	Address string
	// Pinned are the keys pinned for the address.
	Pinned []HostKey
	// Presented is the key the target presented.
	Presented HostKey
	// KnownHosts is the known hosts file that holds the pinned keys.
	KnownHosts string
}

func (e *ChangedHostKeyError) Error() string {
	pinned := make([]string, len(e.Pinned))
	for i, k := range e.Pinned {
		pinned[i] = k.String()
	}
	return fmt.Sprintf("host key for %s has changed: pinned %s in %s, presented %s; refusing to connect",
		e.Address, strings.Join(pinned, ", "), e.KnownHosts, e.Presented)
}

// Is reports whether target is [ErrHostKeyChanged].
func (e *ChangedHostKeyError) Is(target error) bool { return target == ErrHostKeyChanged }

// UnexpectedHostKeyError reports a host key that the target's hostKey
// setting does not name: the key the target presented, or the key pinned
// for it. It is always refused, before anything is read or pinned. It
// matches [ErrHostKeyUnexpected].
type UnexpectedHostKeyError struct {
	// Address is the target's host:port.
	Address string
	// Expected are the fingerprints the setting names.
	Expected []string
	// Presented is the key the target presented; the zero value when the
	// refusal came before the connection, from a pinned key.
	Presented HostKey
	// Pinned are the keys pinned for the address that the setting does
	// not name; empty when the presented key is the one refused.
	Pinned []HostKey
	// KnownHosts is the known hosts file that holds the pinned keys.
	KnownHosts string
}

func (e *UnexpectedHostKeyError) Error() string {
	expected := strings.Join(e.Expected, ", ")
	if len(e.Pinned) > 0 {
		pinned := make([]string, len(e.Pinned))
		for i, k := range e.Pinned {
			pinned[i] = k.String()
		}
		return fmt.Sprintf("host key pinned for %s in %s (%s) is not one the target's hostKey setting names (%s); refusing to connect",
			e.Address, e.KnownHosts, strings.Join(pinned, ", "), expected)
	}
	return fmt.Sprintf("host key presented by %s (%s) is not one the target's hostKey setting names (%s); nothing was read or pinned",
		e.Address, e.Presented, expected)
}

// Is reports whether target is [ErrHostKeyUnexpected].
func (e *UnexpectedHostKeyError) Is(target error) bool { return target == ErrHostKeyUnexpected }

// AuthError reports that the target refused the credential. It matches
// [ErrAuth].
type AuthError struct {
	// Address is the target's host:port.
	Address string
	// User is the login.
	User string
	// Credential is the reference that was tried.
	Credential Credential
	// Offered names what else was offered: "the SSH agent" and the
	// identity files from the ssh configuration.
	Offered []string
	// Skipped names the identity files that were not offered, each with
	// the reason, for example a passphrase-protected key that is not in
	// the agent.
	Skipped []string
	// Err is the underlying error.
	Err error
}

func (e *AuthError) Error() string {
	with := e.Credential.String()
	if len(e.Offered) > 0 {
		with = strings.Join(e.Offered, ", ")
	}
	msg := fmt.Sprintf("authenticate to %s as %s with %s: %v", e.Address, e.User, with, e.Err)
	if len(e.Skipped) > 0 {
		msg += "; not offered: " + strings.Join(e.Skipped, "; ")
	}
	return msg
}

// Unwrap returns the underlying error.
func (e *AuthError) Unwrap() error { return e.Err }

// Is reports whether target is [ErrAuth].
func (e *AuthError) Is(target error) bool { return target == ErrAuth }

// CredentialError reports a credential reference that could not be turned
// into a key, before anything was sent to the target. Its message names
// the reference, never a key or secret value. It matches [ErrCredential].
type CredentialError struct {
	// Credential is the reference.
	Credential Credential
	// Reason says what is wrong, in words safe to log.
	Reason string
	// Err is the underlying error, if any.
	Err error
}

func (e *CredentialError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("credential %s: %s: %v", e.Credential, e.Reason, e.Err)
	}
	return fmt.Sprintf("credential %s: %s", e.Credential, e.Reason)
}

// Unwrap returns the underlying error.
func (e *CredentialError) Unwrap() error { return e.Err }

// Is reports whether target is [ErrCredential].
func (e *CredentialError) Is(target error) bool { return target == ErrCredential }

// UnreachableError reports that no connection could be made. It matches
// [ErrUnreachable].
type UnreachableError struct {
	// Address is the target's host:port.
	Address string
	// Err is the underlying network error.
	Err error
}

func (e *UnreachableError) Error() string {
	return fmt.Sprintf("connect to %s: %v", e.Address, e.Err)
}

// Unwrap returns the underlying error.
func (e *UnreachableError) Unwrap() error { return e.Err }

// Is reports whether target is [ErrUnreachable].
func (e *UnreachableError) Is(target error) bool { return target == ErrUnreachable }

// Phase names the stage whose timeout ran out.
type Phase string

const (
	// PhaseConnect is the TCP connection, key exchange and authentication.
	PhaseConnect Phase = "connect"
	// PhaseCommand is one script run.
	PhaseCommand Phase = "command"
	// PhasePass is the whole pass.
	PhasePass Phase = "pass"
)

// TimeoutError reports that a timeout ran out. It matches [ErrTimeout] and
// [context.DeadlineExceeded]; a connect timeout also matches
// [ErrUnreachable], since nothing was read from the target.
type TimeoutError struct {
	// Phase is the stage that ran out of time.
	Phase Phase
	// Limit is the configured timeout.
	Limit time.Duration
}

func (e *TimeoutError) Error() string {
	return fmt.Sprintf("%s timeout after %s", e.Phase, e.Limit)
}

// Is reports whether target is [ErrTimeout], [context.DeadlineExceeded]
// or, for a connect timeout, [ErrUnreachable].
func (e *TimeoutError) Is(target error) bool {
	switch target {
	case ErrTimeout, context.DeadlineExceeded:
		return true
	case ErrUnreachable:
		return e.Phase == PhaseConnect
	}
	return false
}

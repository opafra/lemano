// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// DefaultPort is the SSH port used when a target does not name one.
const DefaultPort = 22

// DefaultUser is the login used when a target does not name one: a
// dedicated, non-root account that escalates with sudo.
const DefaultUser = "lemano"

// MaxStderr is how much of a script's standard error a session keeps.
// Standard error is for diagnostics; capping it keeps a noisy script from
// exhausting memory.
const MaxStderr = 64 << 10

// Connector opens sessions to targets.
type Connector interface {
	// Open connects to the target, verifies its host key and authenticates.
	// The target's pass timeout starts when Open is called and bounds every
	// later call on the returned session.
	Open(ctx context.Context, t Target) (Session, error)
}

// Session is one open connection to a target. A pass uses one session for
// all its scripts.
type Session interface {
	// Run runs req.Script on the target and streams its standard output to
	// req.Stdout. A script that exits with a non-zero status is not an
	// error: the status is in the result. Run returns an error when the
	// script could not be run or did not finish, for example a
	// [*TimeoutError]; output already streamed stays valid and the caller
	// can record the pass as partial.
	Run(ctx context.Context, req Request) (Result, error)

	// HostKey is the host key the target presented when the session was
	// opened.
	HostKey() HostKey

	// Close closes the connection. It is safe to call more than once.
	Close() error
}

// MaxConcurrentScripts bounds how many scripts a session runs at the
// same time, each on a channel of its own over the one connection. sshd
// accepts 10 channels on a connection by default (MaxSessions); four
// leave room below that and keep a small host's CPUs and disks from
// being taken by one pass.
const MaxConcurrentScripts = 4

// ConcurrentSession is a Session that can run several scripts at the
// same time over its one connection.
type ConcurrentSession interface {
	Session
	// Concurrency returns how many scripts run with mode may run at the
	// same time: 1 when they must run one after another, as under sudo
	// with a password, whose recorded authentication one script's end
	// would remove from under another.
	Concurrency(ctx context.Context, mode SudoMode) (int, error)
}

// Target holds what a connector needs to reach one target: the target
// file's spec.connector, resolved to plain values. Credential is a
// reference (see [ParseCredential]), never a secret value.
//
// A zero Port, an empty User and an empty Credential mean the target file
// does not state them: a resolver may fill them from the user's ssh
// configuration, and the connector applies its defaults to what is left.
type Target struct {
	// Name is the target's name, used in errors.
	Name string
	// Host is a host name or an IP address.
	Host string
	// Port is the SSH port; 0 means [DefaultPort].
	Port int
	// User is the login; empty means [DefaultUser].
	User string
	// Credential is a credential reference; empty means the SSH agent.
	// It is offered before any key the ssh configuration names.
	Credential string
	// Timeouts bounds the connection, each command and the whole pass.
	Timeouts Timeouts

	// SSHConfig asks a resolver to read the user's ssh configuration for
	// this target. The connector itself never reads it.
	SSHConfig bool
	// ProxyJump lists jump hosts in OpenSSH's syntax ([user@]host[:port],
	// separated by commas, reached in order); empty or "none" for none.
	// A resolver turns it into Jumps; without one, the connector reads it
	// as it is (see [ParseProxyJump]).
	ProxyJump string
	// ProxyCommand is a command run on this machine, through the user's
	// shell, whose standard input and output carry the connection to the
	// target; empty or "none" for none. It accepts the tokens %h, %n, %p,
	// %r and %%. It is never logged or shown, nor put in an error.
	ProxyCommand string

	// The fields below come from the user's ssh configuration, through a
	// resolver.

	// IdentityFiles are private or public key files to authenticate
	// with, in order, after Credential.
	IdentityFiles []string
	// DefaultIdentityFiles reports that IdentityFiles are OpenSSH's
	// default files, none being configured: those missing are skipped
	// without a word.
	DefaultIdentityFiles bool
	// IdentityAgent is the SSH agent's socket: empty means SSH_AUTH_SOCK,
	// "none" means no agent.
	IdentityAgent string
	// IdentitiesOnly limits the agent's keys to those of IdentityFiles.
	IdentitiesOnly bool
	// Jumps are the jump hosts to go through, in order, each resolved
	// with its own settings. When set, ProxyJump is not read.
	Jumps []Hop
	// OriginalHost is the host as the target file names it, before the
	// ssh configuration's HostName replaced it: the %n of a proxy
	// command. Empty means Host.
	OriginalHost string

	// Password is a reference to the login password (see
	// [ParseSecretRef]); empty means keys only. The password is offered
	// after the keys, and only once the host key is pinned.
	Password string
	// SudoPassword is a reference to the password sudo asks for; empty
	// means sudo -n only.
	SudoPassword string
	// ReferenceDir is the folder of the target file the password
	// references were read from; a credential helper reads the relative
	// paths of a reference against it. Empty when there is no file.
	ReferenceDir string

	// HostKeys are the host keys the target is expected to present, each
	// an OpenSSH public key line or a SHA256: fingerprint (see
	// [ParseHostKeys]); empty means any key is accepted under the usual
	// pinning rules. When set, the target's key must be one of them
	// before it is pinned or anything is read, and a pinned key that is
	// not one of them is refused. The jump hosts are not covered.
	HostKeys []string
}

// AuthReporter is implemented by sessions that can say which passwords
// were used.
type AuthReporter interface {
	// PasswordsUsed reports whether the login used the password and
	// whether a script ran under sudo with the sudo password.
	PasswordsUsed() (login, sudo bool)
}

// Address returns the target's host and port in host:port form, with the
// host name lowercased, as host names are case-insensitive and known
// hosts entries are matched byte for byte.
func (t Target) Address() string {
	port := t.Port
	if port == 0 {
		port = DefaultPort
	}
	return net.JoinHostPort(strings.ToLower(t.Host), strconv.Itoa(port))
}

// Login returns the user the connector logs in as.
func (t Target) Login() string {
	if t.User == "" {
		return DefaultUser
	}
	return t.User
}

// Validate checks that the target can be connected to safely. The host and
// user end up in known_hosts lines and in the SSH protocol, so separators,
// whitespace and wildcards are refused rather than escaped.
func (t Target) Validate() error {
	if err := validateHost(t.Host); err != nil {
		return fmt.Errorf("target %s: %w", t.Name, err)
	}
	if t.Port < 0 || t.Port > 65535 {
		return fmt.Errorf("target %s: port %d out of range", t.Name, t.Port)
	}
	if err := validateUser(t.Login()); err != nil {
		return fmt.Errorf("target %s: %w", t.Name, err)
	}
	if _, err := ParseCredential(t.Credential); err != nil {
		return fmt.Errorf("target %s: %w", t.Name, err)
	}
	if err := t.Timeouts.Validate(); err != nil {
		return fmt.Errorf("target %s: %w", t.Name, err)
	}
	if err := t.validateRoute(); err != nil {
		return fmt.Errorf("target %s: %w", t.Name, err)
	}
	if _, err := ParseHostKeys(t.HostKeys); err != nil {
		return fmt.Errorf("target %s: %w", t.Name, err)
	}
	for _, ref := range []string{t.Password, t.SudoPassword} {
		if ref == "" {
			continue
		}
		if _, err := ParseSecretRef(ref); err != nil {
			return fmt.Errorf("target %s: %w", t.Name, err)
		}
	}
	return nil
}

func validateHost(host string) error {
	if host == "" {
		return errors.New("host is empty")
	}
	if net.ParseIP(host) != nil {
		return nil
	}
	if len(host) > 253 {
		return errors.New("host name longer than 253 characters")
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" {
			return fmt.Errorf("host %q has an empty label", host)
		}
		if label[0] == '-' {
			return fmt.Errorf("host %q has a label starting with '-'", host)
		}
		for _, r := range label {
			if !isHostRune(r) {
				return fmt.Errorf("host %q contains %q; only letters, digits, '-', '_' and '.' are allowed", host, r)
			}
		}
	}
	return nil
}

func isHostRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
}

func validateUser(user string) error {
	if len(user) > 256 {
		return errors.New("user longer than 256 characters")
	}
	for _, r := range user {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("user %q contains whitespace or a control character", user)
		}
	}
	return nil
}

// Privilege is the privilege a script actually ran with.
type Privilege string

const (
	// PrivilegeRoot means the script ran as root, through sudo -n or
	// because the login is root.
	PrivilegeRoot Privilege = "root"
	// PrivilegeUser means the script ran as the login user.
	PrivilegeUser Privilege = "user"
)

// SudoMode says whether a script runs under sudo -n.
type SudoMode int

const (
	// SudoIfPermitted runs the script under sudo -n when the login user
	// may, and as the login user otherwise. It is the default: a pass
	// without root still reads what it can.
	SudoIfPermitted SudoMode = iota
	// SudoRequired runs the script under sudo -n and fails with
	// [ErrSudoNotPermitted] when the login user may not.
	SudoRequired
	// SudoNever runs the script as the login user.
	SudoNever
)

// String returns the mode's name.
func (m SudoMode) String() string {
	switch m {
	case SudoIfPermitted:
		return "if-permitted"
	case SudoRequired:
		return "required"
	case SudoNever:
		return "never"
	default:
		return "SudoMode(" + strconv.Itoa(int(m)) + ")"
	}
}

// Request is one script to run.
type Request struct {
	// Script is the POSIX sh script, sent on standard input.
	Script []byte
	// Sudo says whether to run it under sudo -n.
	Sudo SudoMode
	// Stdout receives the script's standard output as it arrives. Nil
	// discards it. Run does not return before the last write to Stdout.
	Stdout io.Writer
	// Timeout bounds this run instead of the target's command timeout,
	// for a script that runs many commands under their own limits. Zero
	// means the command timeout. The pass timeout bounds it either way.
	Timeout time.Duration
}

// Result is the outcome of a script that ran to completion.
type Result struct {
	// ExitStatus is the script's exit status.
	ExitStatus int
	// ExitSignal is the signal that ended the script, if any.
	ExitSignal string
	// Privilege is the privilege the script ran with.
	Privilege Privilege
	// Stderr holds the first [MaxStderr] bytes of standard error.
	Stderr []byte
	// StderrTruncated reports that standard error was longer than
	// [MaxStderr].
	StderrTruncated bool
}

// HostKey describes the host key a target presented.
type HostKey struct {
	// Type is the key's algorithm, for example "ssh-ed25519".
	Type string
	// Fingerprint is the key's SHA-256 fingerprint in OpenSSH form,
	// "SHA256:" followed by unpadded base64.
	Fingerprint string
	// NewlyPinned reports that the key was unknown and was pinned when
	// this session was opened.
	NewlyPinned bool
}

// String returns the type and fingerprint, as OpenSSH prints them.
func (k HostKey) String() string {
	return k.Type + " " + k.Fingerprint
}

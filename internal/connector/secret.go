// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
)

// mask is how a [Secret] prints, whatever the verb.
const mask = "(secret)"

// Secret holds a password in memory. It prints as "(secret)" with every
// fmt verb and in JSON, so that it cannot reach a log or an error by
// mistake. Wipe clears it once it is no longer needed.
type Secret struct {
	mu sync.Mutex
	b  []byte
}

// NewSecret takes ownership of b: the caller must not use it afterwards.
func NewSecret(b []byte) *Secret { return &Secret{b: b} }

// Bytes returns the secret's bytes; they stay valid until Wipe.
func (s *Secret) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b
}

// Wipe overwrites the secret with zeros and forgets it.
func (s *Secret) Wipe() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.b)
	s.b = nil
}

// String returns "(secret)".
func (s *Secret) String() string { return mask }

// GoString returns "(secret)".
func (s *Secret) GoString() string { return mask }

// Format prints "(secret)" for every verb.
func (s *Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, mask) }

// MarshalJSON returns "(secret)" as a JSON string.
func (s *Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + mask + `"`), nil }

// MarshalText returns "(secret)".
func (s *Secret) MarshalText() ([]byte, error) { return []byte(mask), nil }

// SecretKind is the kind of a password reference.
type SecretKind string

const (
	// SecretEnv reads the password from an environment variable.
	SecretEnv SecretKind = "env"
	// SecretFile reads the password from a file only its owner can read.
	SecretFile SecretKind = "file"
	// SecretPrompt asks for the password on the terminal, without echo.
	SecretPrompt SecretKind = "prompt"
)

// SecretRef is a parsed password reference: where the password is, never
// the password. It is safe to log.
type SecretRef struct {
	Kind SecretKind
	// Value is the variable name for SecretEnv and the path for
	// SecretFile; empty for SecretPrompt.
	Value string
}

// String returns the reference in the form ParseSecretRef accepts.
func (r SecretRef) String() string {
	if r.Kind == SecretPrompt {
		return string(SecretPrompt)
	}
	return string(r.Kind) + ":" + r.Value
}

// errSecretSyntax never repeats what it rejects: it may be a password
// written where a reference belongs.
var errSecretSyntax = errors.New("a password is given as a reference, env:<NAME>, file:<path> or prompt, never as the password itself")

// ParseSecretRef parses a password reference:
//
//	env:<NAME>    the environment variable NAME
//	file:<path>   a file that only its owner can read
//	prompt        asked on the terminal, once per target and command
//
// Errors never repeat the input.
func ParseSecretRef(ref string) (SecretRef, error) {
	switch {
	case ref == string(SecretPrompt):
		return SecretRef{Kind: SecretPrompt}, nil
	case strings.HasPrefix(ref, "env:"):
		name := strings.TrimPrefix(ref, "env:")
		if !validEnvName(name) {
			return SecretRef{}, errors.New("password env: needs a variable name of letters, digits and '_', not starting with a digit")
		}
		return SecretRef{Kind: SecretEnv, Value: name}, nil
	case strings.HasPrefix(ref, "file:"):
		path := strings.TrimPrefix(ref, "file:")
		if path == "" || strings.ContainsFunc(path, isControl) {
			return SecretRef{}, errors.New("password file: needs a path without control characters")
		}
		return SecretRef{Kind: SecretFile, Value: path}, nil
	default:
		return SecretRef{}, errSecretSyntax
	}
}

// PasswordPurpose says what a password is for.
type PasswordPurpose string

const (
	// PurposeLogin is the SSH login password.
	PurposeLogin PasswordPurpose = "login"
	// PurposeSudo is the password sudo asks for.
	PurposeSudo PasswordPurpose = "sudo"
)

// PasswordRequest asks for the password a reference names.
type PasswordRequest struct {
	Ref     SecretRef
	Purpose PasswordPurpose
	// Target, User and Address say whose password it is, for a prompt.
	Target, User, Address string
}

// PasswordSource returns the password a reference names. The caller wipes
// the secret when done.
type PasswordSource interface {
	Password(ctx context.Context, req PasswordRequest) (*Secret, error)
}

// PasswordKind returns the password of one kind of reference.
type PasswordKind func(ctx context.Context, req PasswordRequest) (*Secret, error)

// Prompter asks for a password on the terminal, without echo. It fails
// when there is no terminal.
type Prompter func(ctx context.Context, label string) ([]byte, error)

// Passwords is the PasswordSource of the built-in reference kinds; other
// kinds can be registered.
type Passwords struct {
	mu    sync.Mutex
	kinds map[SecretKind]PasswordKind
}

// maxPasswordFile is the largest password file read.
const maxPasswordFile = 4 << 10

// NewPasswords returns the built-in kinds: env and file, and prompt
// through prompt (nil when there is no terminal to ask on). lookupEnv nil
// means os.LookupEnv.
func NewPasswords(prompt Prompter, lookupEnv func(string) (string, bool)) *Passwords {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	p := &Passwords{kinds: map[SecretKind]PasswordKind{}}
	p.Register(SecretEnv, func(_ context.Context, req PasswordRequest) (*Secret, error) {
		v, ok := lookupEnv(req.Ref.Value)
		if !ok || v == "" {
			return nil, fmt.Errorf("%s password %s: the environment variable is not set", req.Purpose, req.Ref)
		}
		return NewSecret([]byte(v)), nil
	})
	p.Register(SecretFile, readPasswordFile)
	p.Register(SecretPrompt, func(ctx context.Context, req PasswordRequest) (*Secret, error) {
		if prompt == nil {
			return nil, fmt.Errorf("%s password for %s: no terminal to ask on", req.Purpose, req.Target)
		}
		label := fmt.Sprintf("Password for %s@%s (%s): ", req.User, req.Target, req.Address)
		if req.Purpose == PurposeSudo {
			label = fmt.Sprintf("sudo password for %s on %s: ", req.User, req.Target)
		}
		b, err := prompt(ctx, label)
		if err != nil {
			return nil, fmt.Errorf("%s password for %s: %w", req.Purpose, req.Target, err)
		}
		return NewSecret(b), nil
	})
	return p
}

// Register adds or replaces the source of one reference kind.
func (p *Passwords) Register(kind SecretKind, fn PasswordKind) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kinds[kind] = fn
}

// Password returns the password req names.
func (p *Passwords) Password(ctx context.Context, req PasswordRequest) (*Secret, error) {
	p.mu.Lock()
	fn, ok := p.kinds[req.Ref.Kind]
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%s password: references of kind %q are not supported", req.Purpose, req.Ref.Kind)
	}
	return fn(ctx, req)
}

// readPasswordFile reads a password file: its first line, without the
// line ending. A file others can read is refused, as for a key.
func readPasswordFile(_ context.Context, req PasswordRequest) (*Secret, error) {
	fail := func(reason string) error { return fmt.Errorf("%s password %s: %s", req.Purpose, req.Ref, reason) }
	// The path comes from the operator's own target file.
	f, err := os.Open(req.Ref.Value)
	if err != nil {
		return nil, fail("cannot be opened")
	}
	defer func() { _ = f.Close() }() // read only
	fi, err := f.Stat()
	if err != nil {
		return nil, fail("cannot be read")
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o077 != 0 {
		return nil, fail(fmt.Sprintf("permissions %04o are too open; it must not be readable by group or others", fi.Mode().Perm()))
	}
	b, err := io.ReadAll(io.LimitReader(f, maxPasswordFile+1))
	if err != nil {
		clear(b)
		return nil, fail("cannot be read")
	}
	if len(b) > maxPasswordFile {
		clear(b)
		return nil, fail("too large to be a password")
	}
	line := b
	if i := bytes.IndexAny(b, "\r\n"); i >= 0 {
		line = b[:i]
	}
	out := make([]byte, len(line))
	copy(out, line)
	clear(b)
	if len(out) == 0 {
		return nil, fail("is empty")
	}
	return NewSecret(out), nil
}

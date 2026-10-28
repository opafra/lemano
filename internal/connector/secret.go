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
	// SecretStored reads the password from a secret store, as
	// secret://<name>.
	SecretStored SecretKind = "secret"
	// SecretExternal asks a program of its own for the password, as
	// <scheme>://<anything>: the reference is opaque to Lemano, which
	// only checks that it is well formed and passes it to the helper
	// program of its scheme (see the credential helper protocol).
	SecretExternal SecretKind = "external"
)

// SecretRef is a parsed password reference: where the password is, never
// the password. It is safe to log.
type SecretRef struct {
	Kind SecretKind
	// Value is the variable name for SecretEnv, the path for SecretFile,
	// the secret's name for SecretStored and the whole reference for
	// SecretExternal; empty for SecretPrompt.
	Value string
	// Scheme is the scheme of a SecretExternal reference, the part before
	// "://": letters and digits, lowercase. It names the helper program.
	Scheme string
}

// Label names the kind of the reference for people and records: the kind,
// or the scheme of an external reference. It never holds the part of the
// reference that says where the password is.
func (r SecretRef) Label() string {
	if r.Kind == SecretExternal {
		return r.Scheme
	}
	return string(r.Kind)
}

// String returns the reference in the form ParseSecretRef accepts.
func (r SecretRef) String() string {
	switch r.Kind {
	case SecretPrompt:
		return string(SecretPrompt)
	case SecretStored:
		return secretScheme + r.Value
	case SecretExternal:
		return r.Value
	}
	return string(r.Kind) + ":" + r.Value
}

// errSecretSyntax never repeats what it rejects: it may be a password
// written where a reference belongs.
var errSecretSyntax = errors.New("a password is given as a reference, env:<NAME>, file:<path>, secret://<name>, <scheme>://<reference> for a credential helper, or prompt, never as the password itself")

// Limits of an external reference.
const (
	maxExternalRef    = 4096
	maxExternalScheme = 32
)

// ValidScheme reports whether s can be the scheme of an external
// reference: one to 32 lowercase letters and digits, which is also what
// names a sibling program.
func ValidScheme(s string) bool {
	if s == "" || len(s) > maxExternalScheme {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// parseExternalRef parses <scheme>://<rest> of a scheme Lemano does not
// know. Only its form is checked; what follows the scheme belongs to the
// helper. Errors never repeat the input.
func parseExternalRef(ref string) (SecretRef, bool, error) {
	scheme, rest, found := strings.Cut(ref, "://")
	if !found || !ValidScheme(scheme) {
		return SecretRef{}, false, nil
	}
	switch scheme {
	case "env", "file", string(SecretPrompt), "secret":
		return SecretRef{}, true, fmt.Errorf("password %s:// is not a reference: write it as %s (see the password references in the target file reference)", scheme, builtinForm(scheme))
	}
	if rest == "" || len(ref) > maxExternalRef || strings.ContainsFunc(ref, isControl) {
		return SecretRef{}, true, fmt.Errorf("password %s://: the reference is empty after the scheme, longer than %d characters, or has a control character", scheme, maxExternalRef)
	}
	return SecretRef{Kind: SecretExternal, Scheme: scheme, Value: ref}, true, nil
}

func builtinForm(scheme string) string {
	switch scheme {
	case "env":
		return "env:<NAME>"
	case "file":
		return "file:<path>"
	case "secret":
		return "secret://<name>"
	}
	return "prompt"
}

// ParseSecretRef parses a password reference:
//
//	env:<NAME>      the environment variable NAME
//	file:<path>     a file that only its owner can read
//	secret://<name> a secret stored in a secret store (see SecretProvider)
//	<scheme>://...  asked of the credential helper lemano-<scheme>
//	prompt          asked on the terminal, once per target and command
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
	case strings.HasPrefix(ref, secretScheme):
		name := strings.TrimPrefix(ref, secretScheme)
		if err := ValidateSecretName(name); err != nil {
			return SecretRef{}, err
		}
		return SecretRef{Kind: SecretStored, Value: name}, nil
	case strings.HasPrefix(ref, "file:"):
		path := strings.TrimPrefix(ref, "file:")
		if path == "" || strings.ContainsFunc(path, isControl) {
			return SecretRef{}, errors.New("password file: needs a path without control characters")
		}
		return SecretRef{Kind: SecretFile, Value: path}, nil
	default:
		if r, isExternal, err := parseExternalRef(ref); isExternal {
			return r, err
		}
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
	// Dir is the folder of the target file the reference was read from,
	// for a helper to read the relative paths in its references against;
	// empty when the target did not come from a file.
	Dir string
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
	mu      sync.Mutex
	kinds   map[SecretKind]PasswordKind
	batches map[SecretKind]PasswordBatchKind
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

// ErrSecretNotFound means a secret store has no secret of that name.
var ErrSecretNotFound = errors.New("no such secret")

// SecretProvider holds secrets that references name as secret://<name>:
// Lemano's own encrypted store, or later an external secret manager
// behind the same form. Secret returns the value for the caller to wipe;
// a missing secret gives an error matching ErrSecretNotFound that names
// it, never a value.
type SecretProvider interface {
	Secret(ctx context.Context, name string) (*Secret, error)
}

// StoredPasswords returns the PasswordKind for secret:// references,
// read from provider.
func StoredPasswords(provider SecretProvider) PasswordKind {
	return func(ctx context.Context, req PasswordRequest) (*Secret, error) {
		s, err := provider.Secret(ctx, req.Ref.Value)
		if err != nil {
			return nil, fmt.Errorf("%s password %s: %w", req.Purpose, req.Ref, err)
		}
		return s, nil
	}
}

// maxSecretName is the longest secret name accepted.
const maxSecretName = 256

// ValidateSecretName checks a secret's name: one or more segments
// separated by '/', each of letters, digits, '.', '-', '_' and '@', not
// "." or "..", at most 256 characters in all. Names are case-sensitive.
// Errors never repeat the name, which may be a value typed in the wrong
// place.
func ValidateSecretName(name string) error {
	if len(name) > maxSecretName {
		return fmt.Errorf("a secret name is at most %d characters", maxSecretName)
	}
	return validSecretPath(name)
}

// Register adds or replaces the source of one reference kind.
func (p *Passwords) Register(kind SecretKind, fn PasswordKind) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.kinds[kind] = fn
}

// PasswordResult is the outcome of fetching one password ahead of its use:
// the secret, or the reason it could not be had. Done is false for a
// request that was not fetched ahead, and is left to be asked for when it
// is needed. The caller wipes the secret.
type PasswordResult struct {
	Done   bool
	Secret *Secret
	Err    error
}

// PasswordBatchKind returns the passwords of several requests whose
// references name the same source, in one go, one result for each request in
// order. A kind with a batch is asked for all the passwords of a target at
// once, so that a slow source is read once per connection.
type PasswordBatchKind func(ctx context.Context, reqs []PasswordRequest) []PasswordResult

// PasswordPrefetcher is implemented by a [PasswordSource] that can fetch
// passwords before a connection is made, outside its time limits.
type PasswordPrefetcher interface {
	// Prefetch fetches the passwords of the requests whose kind has a
	// batch, grouping the requests that name the same source so that each
	// source is read once. It returns one result for each request, in
	// order; a request of another kind has a result that is not Done.
	Prefetch(ctx context.Context, reqs []PasswordRequest) []PasswordResult
}

// RegisterBatch adds the batch fetch of one reference kind, for [Prefetch].
func (p *Passwords) RegisterBatch(kind SecretKind, fn PasswordBatchKind) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.batches == nil {
		p.batches = map[SecretKind]PasswordBatchKind{}
	}
	p.batches[kind] = fn
}

// Prefetch fetches the passwords of the requests whose kind has a batch.
func (p *Passwords) Prefetch(ctx context.Context, reqs []PasswordRequest) []PasswordResult {
	results := make([]PasswordResult, len(reqs))
	p.mu.Lock()
	batches := p.batches
	p.mu.Unlock()
	done := make([]bool, len(reqs))
	for i, req := range reqs {
		fn, ok := batches[req.Ref.Kind]
		if !ok || done[i] {
			continue
		}
		// Every request that names the same source goes in one batch.
		group := []int{i}
		for j := i + 1; j < len(reqs); j++ {
			if !done[j] && sameSource(req.Ref, reqs[j].Ref) && req.Dir == reqs[j].Dir {
				group = append(group, j)
			}
		}
		batch := make([]PasswordRequest, len(group))
		for k, idx := range group {
			batch[k] = reqs[idx]
			done[idx] = true
		}
		out := fn(ctx, batch)
		for k, idx := range group {
			if k < len(out) {
				results[idx] = out[k]
			} else {
				results[idx].Err = errors.New("the password source gave no answer")
			}
			results[idx].Done = true
		}
	}
	return results
}

// sameSource reports whether two references name the same place to read.
func sameSource(a, b SecretRef) bool {
	return a.Kind == b.Kind && a.Scheme == b.Scheme && a.Value == b.Value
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

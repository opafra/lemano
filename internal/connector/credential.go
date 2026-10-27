// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package connector

import (
	"errors"
	"fmt"
	"strings"
)

// CredentialKind is the kind of a credential reference.
type CredentialKind string

const (
	// CredentialAgent uses the keys of the SSH agent at SSH_AUTH_SOCK.
	CredentialAgent CredentialKind = "agent"
	// CredentialFile reads an unencrypted private key file. Keys with a
	// passphrase are used through the agent instead.
	CredentialFile CredentialKind = "file"
	// CredentialEnv reads a private key from an environment variable.
	CredentialEnv CredentialKind = "env"
	// CredentialSecret asks a secret provider for the key.
	CredentialSecret CredentialKind = "secret"
)

const secretScheme = "secret://"

// Credential is a parsed credential reference. It never holds a key or a
// secret, only where to find one, so it is safe to log.
type Credential struct {
	// Kind is the reference's kind.
	Kind CredentialKind
	// Value is the file path for CredentialFile, the variable name for
	// CredentialEnv and the path after "secret://" for CredentialSecret.
	// It is empty for CredentialAgent.
	Value string
}

// String returns the reference in the form ParseCredential accepts.
func (c Credential) String() string {
	switch c.Kind {
	case CredentialAgent:
		return "agent"
	case CredentialSecret:
		return secretScheme + c.Value
	default:
		return string(c.Kind) + ":" + c.Value
	}
}

// errCredentialSyntax is deliberately generic: a malformed reference may be
// a key or a password pasted by mistake, so it is never echoed back.
var errCredentialSyntax = errors.New("credential reference is not one of agent, file:<path>, env:<NAME> or secret://<path>")

// ParseCredential parses a credential reference:
//
//	agent             the SSH agent at SSH_AUTH_SOCK (also the meaning of "")
//	file:<path>       an unencrypted private key file
//	env:<NAME>        a private key in the environment variable NAME
//	secret://<path>   a key held by a secret provider, for example secret://ssh/lemano
//
// Errors never repeat the input, which may be a secret pasted in the wrong
// place.
func ParseCredential(ref string) (Credential, error) {
	switch {
	case ref == "" || ref == "agent":
		return Credential{Kind: CredentialAgent}, nil
	case strings.HasPrefix(ref, "file:"):
		path := strings.TrimPrefix(ref, "file:")
		if path == "" || strings.ContainsFunc(path, isControl) {
			return Credential{}, errors.New("credential file: needs a path without control characters")
		}
		return Credential{Kind: CredentialFile, Value: path}, nil
	case strings.HasPrefix(ref, "env:"):
		name := strings.TrimPrefix(ref, "env:")
		if !validEnvName(name) {
			return Credential{}, errors.New("credential env: needs a variable name of letters, digits and '_', not starting with a digit")
		}
		return Credential{Kind: CredentialEnv, Value: name}, nil
	case strings.HasPrefix(ref, secretScheme):
		path := strings.TrimPrefix(ref, secretScheme)
		if err := validSecretPath(path); err != nil {
			return Credential{}, err
		}
		return Credential{Kind: CredentialSecret, Value: path}, nil
	default:
		return Credential{}, errCredentialSyntax
	}
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f }

func validEnvName(name string) bool {
	if name == "" || (name[0] >= '0' && name[0] <= '9') {
		return false
	}
	for _, r := range name {
		if r != '_' && !isAlnum(r) {
			return false
		}
	}
	return true
}

func isAlnum(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

// validSecretPath accepts slash-separated segments of letters, digits and
// ".-_@", without "." or ".." segments, so that a path means the same thing
// to every provider and cannot climb out of its namespace.
func validSecretPath(path string) error {
	if len(path) > maxSecretName {
		return fmt.Errorf("a secret name is longer than %d characters", maxSecretName)
	}
	if path == "" {
		return errors.New("a secret name is empty; for example secret://ssh/lemano")
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("a secret name has an empty, '.' or '..' segment")
		}
		for _, r := range seg {
			if !isAlnum(r) && !strings.ContainsRune(".-_@", r) {
				return errors.New("a secret name may contain only letters, digits, '/', '.', '-', '_' and '@'")
			}
		}
	}
	return nil
}

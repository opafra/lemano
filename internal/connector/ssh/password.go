// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ssh

import (
	"context"
	"errors"
	"sync"
	"unsafe"

	gossh "golang.org/x/crypto/ssh"

	"github.com/opafra/lemano/internal/connector"
)

// errNoPasswords is returned for a password reference when the connector
// has no password source.
var errNoPasswords = errors.New("no password source configured")

// errKeyboardRefused is returned to a keyboard-interactive server that
// asks again or asks for an answer that would be shown: neither gets the
// password. It ends the authentication as refused.
var errKeyboardRefused = errors.New("keyboard-interactive: the server asks for something other than the password")

// passwordAuth offers one password, through the "password" method and
// then "keyboard-interactive", each tried once. The password is fetched
// when the server first asks for it, after the host key was checked, so
// it is never sent to a host whose key is not pinned; a password to type
// is asked for before connecting instead (see prefetch).
type passwordAuth struct {
	source connector.PasswordSource
	req    connector.PasswordRequest
	ctx    context.Context

	mu      sync.Mutex
	fetched bool
	secret  *connector.Secret
	err     error
	used    bool
	asked   int
}

// preload takes a password that was fetched ahead of the connection. A
// failure is kept, not reported: it matters only if the server asks for the
// password, so that a target whose key works does not fail for a password it
// never needed.
func (a *passwordAuth) preload(r connector.PasswordResult) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.fetched, a.secret, a.err = true, r.Secret, r.Err
}

// prefetch fetches the passwords whose source can give a target's passwords
// in one go (see [connector.PasswordPrefetcher]), before the time limits of
// the connection start, and returns the login and the sudo password, nil
// for one that was not fetched. Nothing is fetched when the source cannot.
func (c *Connector) prefetch(ctx context.Context, t connector.Target) (login, sudo *connector.PasswordResult) {
	pf, ok := c.passwords.(connector.PasswordPrefetcher)
	if !ok {
		return nil, nil
	}
	var reqs []connector.PasswordRequest
	var purposes []connector.PasswordPurpose
	for _, p := range []struct {
		ref     string
		purpose connector.PasswordPurpose
	}{{t.Password, connector.PurposeLogin}, {t.SudoPassword, connector.PurposeSudo}} {
		if p.ref == "" {
			continue
		}
		ref, err := connector.ParseSecretRef(p.ref) // checked by Validate
		if err != nil {
			continue
		}
		reqs = append(reqs, connector.PasswordRequest{Ref: ref, Purpose: p.purpose, Dir: t.ReferenceDir, Target: t.Name, User: t.Login(), Address: t.Address()})
		purposes = append(purposes, p.purpose)
	}
	if len(reqs) == 0 {
		return nil, nil
	}
	for i, r := range pf.Prefetch(ctx, reqs) {
		if !r.Done {
			continue
		}
		r := r
		if purposes[i] == connector.PurposeLogin {
			login = &r
		} else {
			sudo = &r
		}
	}
	return login, sudo
}

// wipeResult wipes the secret of a fetched password that is not used.
func wipeResult(r *connector.PasswordResult) {
	if r != nil {
		r.Secret.Wipe()
	}
}

// prefetch fetches the password now, outside the connect timeout: a
// password typed at a prompt takes longer than a key exchange.
func (a *passwordAuth) prefetch() error {
	if a.req.Ref.Kind != connector.SecretPrompt {
		return nil
	}
	_, err := a.get()
	return err
}

func (a *passwordAuth) get() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.fetched {
		a.fetched = true
		if a.source == nil {
			a.err = errNoPasswords
		} else {
			a.secret, a.err = a.source.Password(a.ctx, a.req)
		}
	}
	if a.err != nil {
		return nil, a.err
	}
	b := a.secret.Bytes()
	if len(b) == 0 {
		return nil, errors.New("the password is empty")
	}
	return b, nil
}

// view returns b as a string without copying it: x/crypto takes the
// password as a string, and a copy could not be wiped. The string is only
// read while the handshake runs, before wipe.
func view(b []byte) string {
	return unsafe.String(&b[0], len(b)) //nolint:gosec // G103: shares the bytes that wipe clears, see above
}

func (a *passwordAuth) password() (string, error) {
	b, err := a.get()
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.used = true
	a.mu.Unlock()
	return view(b), nil
}

func (a *passwordAuth) keyboardInteractive(_, _ string, questions []string, echos []bool) ([]string, error) {
	if len(questions) == 0 {
		return nil, nil // an information round
	}
	a.mu.Lock()
	a.asked++
	again := a.asked > 1
	a.mu.Unlock()
	if again {
		return nil, errKeyboardRefused
	}
	b, err := a.get()
	if err != nil {
		return nil, err
	}
	answers := make([]string, len(questions))
	for i := range questions {
		if echos[i] {
			return nil, errKeyboardRefused
		}
		answers[i] = view(b)
	}
	a.mu.Lock()
	a.used = true
	a.mu.Unlock()
	return answers, nil
}

func (a *passwordAuth) methods() []gossh.AuthMethod {
	return []gossh.AuthMethod{gossh.PasswordCallback(a.password), gossh.KeyboardInteractive(a.keyboardInteractive)}
}

func (a *passwordAuth) wasUsed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.used
}

func (a *passwordAuth) wipe() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.secret.Wipe()
}

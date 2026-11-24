// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/ssh"
	"github.com/opafra/lemano/internal/crypto"
	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/targets"
)

// Errors of the engine itself, to be tested with errors.Is.
var (
	// ErrInvalid means a request is malformed.
	ErrInvalid = errors.New("invalid request")
	// ErrNotFound means a target or generation is unknown.
	ErrNotFound = errors.New("not found")
	// ErrIdentityChanged means a target's machine identity changed and
	// waits for confirmation.
	ErrIdentityChanged = errors.New("machine identity changed")
)

// invalidf returns an error matching ErrInvalid.
func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// APIError turns an error from the engine or the packages below it into
// the typed error of the API boundary. A nil error gives nil; an error
// that already is a *v1alpha1.Error is returned as it is. Messages are the
// errors' own text, which never holds secrets.
func APIError(err error) *v1alpha1.Error {
	if err == nil {
		return nil
	}
	var ae *v1alpha1.Error
	if errors.As(err, &ae) {
		return ae
	}
	e := &v1alpha1.Error{Reason: v1alpha1.ReasonInternal, Message: err.Error()}

	var jump *connector.JumpHostError
	if errors.As(err, &jump) {
		e.JumpHost = jump.Address
	}
	var (
		held      *LockHeldError
		unknown   *connector.UnknownHostKeyError
		changed   *connector.ChangedHostKeyError
		unexpect  *connector.UnexpectedHostKeyError
		loadErrs  targets.Errors
		identity  *identityChangedError
		schemaErr *store.SchemaError
	)
	switch {
	case trialAPIError(err, e):
	case errors.Is(err, context.Canceled):
		e.Reason = v1alpha1.ReasonCanceled
	case errors.As(err, &held):
		e.Reason = v1alpha1.ReasonLockHeld
		e.Target = held.Target
		h := apiHolder(held.Holder)
		e.Holder = &h
	case errors.Is(err, ErrNotLocked):
		e.Reason = v1alpha1.ReasonNotLocked
	case errors.As(err, &unknown):
		e.Reason = v1alpha1.ReasonHostKeyUnknown
		e.HostKey = apiHostKey(unknown.Presented)
	case errors.As(err, &changed):
		e.Reason = v1alpha1.ReasonHostKeyChanged
		e.HostKey = apiHostKey(changed.Presented)
		for _, k := range changed.Pinned {
			e.PinnedKeys = append(e.PinnedKeys, *apiHostKey(k))
		}
	case errors.As(err, &unexpect):
		e.Reason = v1alpha1.ReasonHostKeyUnexpected
		if unexpect.Presented.Fingerprint != "" {
			e.HostKey = apiHostKey(unexpect.Presented)
		}
		for _, k := range unexpect.Pinned {
			e.PinnedKeys = append(e.PinnedKeys, *apiHostKey(k))
		}
	case errors.Is(err, ssh.ErrFingerprintMismatch):
		e.Reason = v1alpha1.ReasonFingerprintMismatch
	case errors.As(err, &identity):
		e.Reason = v1alpha1.ReasonIdentityChanged
		e.Target = identity.target
	case errors.Is(err, connector.ErrUnreachable), errors.Is(err, connector.ErrAuth),
		errors.Is(err, connector.ErrCredential), errors.Is(err, connector.ErrTimeout),
		errors.Is(err, connector.ErrSSHConfig):
		e.Reason = v1alpha1.ReasonUnreachable
	case errors.As(err, &loadErrs):
		e.Reason = v1alpha1.ReasonInvalidTargets
	case errors.Is(err, ErrInvalid):
		e.Reason = v1alpha1.ReasonInvalid
	case errors.Is(err, ErrNotFound), errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrNoStore),
		errors.Is(err, connector.ErrSecretNotFound):
		e.Reason = v1alpha1.ReasonNotFound
	case errors.Is(err, store.ErrStoreExists):
		e.Reason = v1alpha1.ReasonAlreadyExists
	case errors.Is(err, store.ErrCorrupt), errors.As(err, &schemaErr), errors.Is(err, store.ErrNotStore),
		// Sealed data in the store that does not open whole: altered,
		// cut short, or in a form this build cannot read.
		errors.Is(err, crypto.ErrAuthFailed), errors.Is(err, crypto.ErrTruncated),
		errors.Is(err, crypto.ErrMalformed), errors.Is(err, crypto.ErrUnsupportedVersion),
		errors.Is(err, crypto.ErrInvalidMetadata):
		e.Reason = v1alpha1.ReasonIntegrity
	case errors.Is(err, crypto.ErrWrongKey), errors.Is(err, crypto.ErrShortPassphrase),
		errors.Is(err, crypto.ErrInvalidKey), errors.Is(err, crypto.ErrKeyFilePermissions):
		e.Reason = v1alpha1.ReasonKey
	case errors.Is(err, fs.ErrNotExist):
		// A key file or target file that does not exist.
		e.Reason = v1alpha1.ReasonNotFound
	}
	return e
}

func apiHolder(h Holder) v1alpha1.LockHolder {
	return v1alpha1.LockHolder{
		ID: h.ID, User: h.User, Hostname: h.Hostname, PID: h.PID,
		Command: h.Command, EngineVersion: h.EngineVersion, AcquiredAt: h.AcquiredAt.UTC(),
	}
}

func apiHostKey(k connector.HostKey) *v1alpha1.HostKey {
	return &v1alpha1.HostKey{Type: k.Type, Fingerprint: k.Fingerprint, NewlyPinned: k.NewlyPinned}
}

// identityChangedError reports a target whose machine identity changed. It
// matches ErrIdentityChanged.
type identityChangedError struct {
	target string
}

func (e *identityChangedError) Error() string {
	return fmt.Sprintf("the machine identity of %s changed; nothing is recorded as an ordinary change until it is confirmed with: lemano target confirm-identity %s", e.target, e.target)
}

func (e *identityChangedError) Is(target error) bool { return target == ErrIdentityChanged }

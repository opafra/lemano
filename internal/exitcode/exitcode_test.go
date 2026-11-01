// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package exitcode

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestForReason(t *testing.T) {
	for reason, want := range map[v1alpha1.Reason]int{
		"":                                  OK,
		v1alpha1.ReasonInvalid:              Usage,
		v1alpha1.ReasonInvalidTargets:       Error,
		v1alpha1.ReasonNotFound:             Error,
		v1alpha1.ReasonAlreadyExists:        Error,
		v1alpha1.ReasonKey:                  Error,
		v1alpha1.ReasonUnreachable:          Connection,
		v1alpha1.ReasonHostKeyUnknown:       Identity,
		v1alpha1.ReasonHostKeyChanged:       Identity,
		v1alpha1.ReasonFingerprintMismatch:  Identity,
		v1alpha1.ReasonIdentityChanged:      Identity,
		v1alpha1.ReasonLockHeld:             Lock,
		v1alpha1.ReasonNotLocked:            Error,
		v1alpha1.ReasonIntegrity:            Integrity,
		v1alpha1.ReasonCanceled:             Interrupted,
		v1alpha1.ReasonConfirmationRequired: Confirmation,
		v1alpha1.ReasonPartial:              Partial,
		v1alpha1.ReasonInternal:             Error,
	} {
		if got := ForReason(reason); got != want {
			t.Errorf("ForReason(%q) = %d, want %d", reason, got, want)
		}
	}
}

func TestReasonForIsTheInverseWhereThereIsOne(t *testing.T) {
	for _, code := range []int{Usage, Connection, Lock, Integrity, Partial, Confirmation, Interrupted} {
		if got := ForReason(ReasonFor(code)); got != code {
			t.Errorf("code %d -> %s -> %d", code, ReasonFor(code), got)
		}
	}
	if ReasonFor(Error) != v1alpha1.ReasonInternal || ReasonFor(Identity) != v1alpha1.ReasonIdentityChanged {
		t.Error("unexpected reasons for 1 and 4")
	}
}

func TestHintNamesTheFlagAndTheFingerprint(t *testing.T) {
	h := Hint(&v1alpha1.Error{Reason: v1alpha1.ReasonHostKeyUnknown, HostKey: &v1alpha1.HostKey{Fingerprint: "SHA256:abc"}})
	if !strings.Contains(h, "--accept-new-host-key") || !strings.Contains(h, "SHA256:abc") {
		t.Errorf("hint = %q", h)
	}
	if h := Hint(&v1alpha1.Error{Reason: v1alpha1.ReasonLockHeld, Target: "web1"}); !strings.Contains(h, "lemano unlock web1 --force") {
		t.Errorf("lock hint = %q", h)
	}
	if Hint(&v1alpha1.Error{Reason: v1alpha1.ReasonInternal}) != "" {
		t.Error("a hint for a reason without one")
	}
}

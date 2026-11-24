// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"errors"
	"fmt"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/exitcode"
)

// A key the target's hostKey setting does not name has its own reason,
// carries the presented and the pinned keys, and exits as a host identity
// failure does.
func TestUnexpectedHostKeyError(t *testing.T) {
	presented := connector.HostKey{Type: "ssh-ed25519", Fingerprint: "SHA256:presented"}
	pinned := connector.HostKey{Type: "ssh-ed25519", Fingerprint: "SHA256:pinned"}

	err := fmt.Errorf("open: %w", &connector.UnexpectedHostKeyError{
		Address: "web:22", Expected: []string{"SHA256:wanted"}, Presented: presented})
	got := APIError(err)
	if got.Reason != v1alpha1.ReasonHostKeyUnexpected || got.HostKey == nil || got.HostKey.Fingerprint != "SHA256:presented" || len(got.PinnedKeys) != 0 {
		t.Errorf("presented key: %+v", got)
	}
	if code := exitcode.ForReason(got.Reason); code != exitcode.Identity {
		t.Errorf("exit code = %d, want %d", code, exitcode.Identity)
	}
	if exitcode.Hint(got) == "" {
		t.Error("no hint")
	}

	err = &connector.UnexpectedHostKeyError{Address: "web:22", Expected: []string{"SHA256:wanted"}, Pinned: []connector.HostKey{pinned}}
	got = APIError(err)
	if got.Reason != v1alpha1.ReasonHostKeyUnexpected || got.HostKey != nil || len(got.PinnedKeys) != 1 || got.PinnedKeys[0].Fingerprint != "SHA256:pinned" {
		t.Errorf("pinned key: %+v", got)
	}
	if !errors.Is(err, connector.ErrHostKeyUnexpected) || errors.Is(err, connector.ErrHostKeyChanged) {
		t.Error("the error matches the wrong classes")
	}
}

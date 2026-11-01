// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/client"
)

// brokenStore fails every read of the targets with an error of the API.
type brokenStore struct {
	recordFake
	err *v1alpha1.Error
}

func (f *brokenStore) GetTargets(context.Context, v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
	return nil, f.err
}

// A store that cannot be opened keeps the reason of its error through the
// explanation: lemano ansible exits with the code lemano gives it, and the
// JSON error object carries the reason, with the message as before.
func TestStoreErrorKeepsItsReason(t *testing.T) {
	for _, tt := range []struct {
		reason v1alpha1.Reason
		code   int
	}{
		{v1alpha1.ReasonKey, 1},
		{v1alpha1.ReasonIntegrity, 6},
		{v1alpha1.ReasonLockHeld, 5},
		{v1alpha1.ReasonUnreachable, 3},
	} {
		f := &brokenStore{err: &v1alpha1.Error{Reason: tt.reason, Message: "the store says no"}}
		var stdout, stderr bytes.Buffer
		code := Run(t.Context(), []string{"record", "begin"}, Options{
			Stdin:  strings.NewReader(`{"run":{"id":"r"},"hosts":["web"]}`),
			Stdout: &stdout, Stderr: &stderr,
			NewClient: func() (client.Interface, error) { return f, nil },
		})
		if code != tt.code {
			t.Errorf("%s: exit %d, want %d; stderr %s", tt.reason, code, tt.code, stderr.String())
		}
		// The error object (-o json) carries the reason and the message.
		b := errorBody(storeError(f.err), tt.code)
		if b.Reason != string(tt.reason) || b.ExitCode != tt.code ||
			!strings.HasPrefix(b.Message, "the store cannot be opened (the store says no): set LEMANO_PASSPHRASE") {
			t.Errorf("%s: error object %+v", tt.reason, b)
		}
	}
	// In text the message is as it was.
	f := &brokenStore{err: &v1alpha1.Error{Reason: v1alpha1.ReasonIntegrity, Message: "corrupt"}}
	var stderr bytes.Buffer
	Run(t.Context(), []string{"record", "begin"}, Options{
		Stdin: strings.NewReader(`{"run":{"id":"r"},"hosts":["web"]}`), Stdout: &bytes.Buffer{}, Stderr: &stderr,
		NewClient: func() (client.Interface, error) { return f, nil },
	})
	if !strings.HasPrefix(stderr.String(), "error: the store cannot be opened (corrupt): set LEMANO_PASSPHRASE") {
		t.Errorf("text: %q", stderr.String())
	}
}

// A host whose reading failed for a reason of the API has that reason's
// code in the report, not the partial one.
func TestHostFailureKeepsItsReasonInTheReport(t *testing.T) {
	h := RecordHostResult{Host: "a", Reason: "x", ErrorReason: apiReason(&v1alpha1.Error{Reason: v1alpha1.ReasonIntegrity})}
	if got := notReadCode([]RecordHostResult{h}); got != 6 {
		t.Errorf("code %d, want 6", got)
	}
}

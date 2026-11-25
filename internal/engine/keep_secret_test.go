// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"errors"
	"testing"

	"github.com/opafra/lemano/internal/store"
)

// A text that looks like a secret is never stored, even encrypted; any
// other is kept.
func TestKeepSkipsSecretTexts(t *testing.T) {
	h := newBuiltinHarness(t)
	for text, kept := range map[string]bool{
		"/usr/local/bin/sync --password hunter2-value": false,
		"/usr/local/bin/sync --verbose":                true,
	} {
		sealed := h.eng.seal([]byte(text))
		if err := h.eng.keep(t.Context(), sealed, []byte(text)); err != nil {
			t.Fatal(err)
		}
		_, err := h.eng.store.Kept(t.Context(), sealed)
		if kept && err != nil || !kept && !errors.Is(err, store.ErrNotFound) {
			t.Errorf("text %q: Kept error = %v, want kept=%v", text, err, kept)
		}
	}
}

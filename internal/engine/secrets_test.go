// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
)

func TestSetSecretWipes(t *testing.T) {
	h := newHarness(t)
	value := []byte("wipe-me-please")
	resp, err := h.eng.SetSecret(t.Context(), v1alpha1.SetSecretRequest{Name: "secret://lab/pw", Value: value})
	if err != nil || resp.Name != "lab/pw" || resp.Replaced {
		t.Fatalf("SetSecret = %+v, %v", resp, err)
	}
	for _, c := range value {
		if c != 0 {
			t.Fatal("the value was not wiped after it was stored")
		}
	}
	s, err := h.eng.Secrets().Secret(t.Context(), "lab/pw")
	if err != nil || string(s.Bytes()) != "wipe-me-please" {
		t.Fatalf("Secret = %v, %v", s, err)
	}
	s.Wipe()
	_, err = h.eng.Secrets().Secret(t.Context(), "lab/none")
	if !errors.Is(err, connector.ErrSecretNotFound) || !strings.Contains(err.Error(), "lab/none") {
		t.Errorf("a missing secret: %v", err)
	}
	if e := APIError(err); e.Reason != v1alpha1.ReasonNotFound {
		t.Errorf("reason %s", e.Reason)
	}
	if _, err := h.eng.SetSecret(t.Context(), v1alpha1.SetSecretRequest{Name: "a//b", Value: []byte("x")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a bad name: %v", err)
	}
}

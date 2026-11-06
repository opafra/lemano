// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/opafra/lemano/internal/store"
	"github.com/opafra/lemano/internal/testutil"
)

// TestGenerationTooLargeKeepsThePass: a pass whose generation is larger
// than a generation can hold writes none, and is still recorded, partial,
// with the reason.
func TestGenerationTooLargeKeepsThePass(t *testing.T) {
	if testing.Short() {
		t.Skip("reads 60,000 objects")
	}
	h := newBuiltinHarness(t)
	objs := make([]testutil.Object, 0, 60000)
	for i := range 60000 {
		// Sysctl names of about 120 characters: 60,000 of them are over
		// 8 MiB in a generation.
		id := fmt.Sprintf("net.ipv4.conf.%s.%06d", strings.Repeat("x", 100), i)
		objs = append(objs, testutil.Object{Kind: "Sysctl", ID: id, Fields: [][2]string{{"live", "1"}}})
	}
	h.host("web-07", inventory(objs...))
	res := h.discoverFull(t, target("web-07", nil))
	if res.Generation != nil {
		t.Fatalf("generation %d written, want none", *res.Generation)
	}
	if res.Error == nil || !strings.Contains(res.Error.Message, "larger than 8 MiB") {
		t.Errorf("error = %+v, want the generation's size named", res.Error)
	}
	p, err := h.store.LatestPass(t.Context(), "web-07")
	if err != nil {
		t.Fatalf("the pass was not recorded: %v", err)
	}
	if p.Result != store.PassPartial || p.Generation != nil {
		t.Errorf("pass = %s, generation %v; want partial without a generation", p.Result, p.Generation)
	}
	found := false
	for _, e := range p.Errors {
		found = found || (e.Kind == "engine" && e.Scope == "generation")
	}
	if !found {
		t.Errorf("pass errors = %+v, want the generation's size", p.Errors)
	}
}

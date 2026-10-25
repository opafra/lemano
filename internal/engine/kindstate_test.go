// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/testutil"
)

// unsupportedStream is what a host prints when the Sysctl kind says it
// cannot apply there (the engine tests read one kind, Sysctl).
func unsupportedStream() fake.Response {
	return fake.Response{Stdout: testutil.Stream{
		Facts:      testutil.DebianFacts("web-07"),
		KindErrors: []testutil.KindError{{Kind: "Sysctl", Scope: "", Message: discovery.UnsupportedMessage}},
	}.Bytes()}
}

func TestUnsupportedKindLeavesThePassComplete(t *testing.T) {
	h := newHarness(t)
	h.host("web-07", unsupportedStream(), unsupportedStream())

	res := h.discoverFull(t, target("web-07", nil))
	if res.Result != v1alpha1.PassChanged || res.Generation == nil || *res.Generation != 0 || len(res.Errors) != 0 {
		t.Fatalf("pass = result %s, generation %v, errors %+v; want a complete first pass without errors", res.Result, res.Generation, res.Errors)
	}
	want := &v1alpha1.Coverage{KindsRead: []string{}, KindsFailed: []string{}, KindsUnsupported: []string{"Sysctl"}, Objects: map[string]int{}}
	if diff := cmp.Diff(want, res.Coverage); diff != "" {
		t.Errorf("coverage (-want +got):\n%s", diff)
	}

	g, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Objects) != 0 || !slices.Equal(g.Observation.KindsUnsupported, []string{"Sysctl"}) {
		t.Errorf("generation 0: objects %v, kindsUnsupported %v; want none and Sysctl", keys(g.Objects), g.Observation.KindsUnsupported)
	}
	st, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Status.Coverage; c == nil || !slices.Equal(c.KindsUnsupported, []string{"Sysctl"}) {
		t.Errorf("get target coverage = %+v, want Sysctl unsupported", c)
	}

	// Nothing changed on the second pass: no generation.
	if again := h.discoverFull(t, target("web-07", nil)); again.Result != v1alpha1.PassUnchanged || again.Generation != nil {
		t.Errorf("second pass = %s, generation %v; want unchanged", again.Result, again.Generation)
	}
}

func TestGenerationWithoutUnsupportedKindsIsUnchanged(t *testing.T) {
	// The field is absent unless a kind is unsupported, so the generations
	// (and their hashes) of every host a kind supports are what they were.
	h := newHarness(t)
	h.host("web-07", inventory(sysctl("vm.swappiness", "60")))
	h.discoverFull(t, target("web-07", nil))
	g, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(g.Observation)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "kindsUnsupported") || strings.Contains(string(b), "kindsSkipped") {
		t.Errorf("the observation of a generation read in full mentions a kind state: %s", b)
	}
}

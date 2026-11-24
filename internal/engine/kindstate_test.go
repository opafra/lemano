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
	"github.com/opafra/lemano/internal/connector"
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

// userSkippedStream is what a target declared to run without root prints when
// Sysctl needs root and prints nothing.
func userSkippedStream() fake.Response {
	return fake.Response{
		Stdout: testutil.Stream{
			Facts:      testutil.DropFact(testutil.DebianFacts("web-07"), discovery.FactSSHPermitRootLogin),
			Errors:     [][2]string{{discovery.FactSSHPermitRootLogin, "permission denied"}},
			KindErrors: []testutil.KindError{{Kind: "Sysctl", Scope: "", Message: "permission denied"}},
		}.Bytes(),
		Privilege: connector.PrivilegeUser,
	}
}

func TestUnsupportedKindLeavesThePassComplete(t *testing.T) {
	h := newHarness(t)
	h.host("web-07", unsupportedStream())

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
		t.Errorf("target show coverage = %+v, want Sysctl unsupported", c)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := hist.Generations[0].Summary; got != "first discovery; Sysctl not supported on this host" {
		t.Errorf("history summary = %q", got)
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

func TestUnsupportedKindThenRead(t *testing.T) {
	h := newHarness(t)
	h.host("web-07", unsupportedStream(), unsupportedStream(), inventory(sysctl("vm.swappiness", "60")))

	h.discoverFull(t, target("web-07", nil))
	// Still unsupported: nothing changed, no generation.
	if res := h.discoverFull(t, target("web-07", nil)); res.Result != v1alpha1.PassUnchanged || res.Generation != nil {
		t.Fatalf("second pass = %s, generation %v; want unchanged", res.Result, res.Generation)
	}
	// The host now has what the kind reads (a package manager was
	// installed): a generation, and the kind change instead of an added
	// object.
	res := h.discoverFull(t, target("web-07", nil))
	if res.Generation == nil || *res.Generation != 1 {
		t.Fatalf("third pass = %+v, want generation 1", res)
	}
	wantKinds := []v1alpha1.KindChange{{Kind: "Sysctl", From: v1alpha1.KindStateUnsupported, To: v1alpha1.KindStateRead}}
	if diff := cmp.Diff(wantKinds, res.Kinds); diff != "" {
		t.Errorf("kinds (-want +got):\n%s", diff)
	}
	if res.Objects == nil || len(res.Objects.Added) != 0 {
		t.Errorf("objects = %+v, want none listed as added", res.Objects)
	}
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(wantKinds, d.Kinds); diff != "" {
		t.Errorf("diff kinds (-want +got):\n%s", diff)
	}
	if len(d.Objects.Added)+len(d.Objects.Removed)+len(d.Objects.Changed) != 0 {
		t.Errorf("diff objects = %+v, want none listed", d.Objects)
	}
	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := hist.Generations[1].Summary; !strings.Contains(got, "Sysctl now read") || strings.Contains(got, "1 added") {
		t.Errorf("history summary = %q", got)
	}
}

func TestDiffNamesAKindSkippedInOneGeneration(t *testing.T) {
	h := newHarness(t)
	h.host("web-07",
		inventory(sysctl("vm.swappiness", "60"), sysctl("net.ipv4.ip_forward", "0")),
		userSkippedStream(),
		inventory(sysctl("vm.swappiness", "10"), sysctl("net.ipv4.ip_forward", "0")))

	h.discoverFull(t, target("web-07", nil))
	h.discoverFull(t, userTarget("web-07"))
	h.discoverFull(t, target("web-07", nil))

	// Generation 0 read as root, 1 skipped, 2 read again with a change.
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []v1alpha1.KindChange{{Kind: "Sysctl", From: v1alpha1.KindStateRead, To: v1alpha1.KindStateSkipped}}
	if diff := cmp.Diff(want, d.Kinds); diff != "" {
		t.Errorf("diff 0 1 kinds (-want +got):\n%s", diff)
	}
	if n := len(d.Objects.Added) + len(d.Objects.Removed) + len(d.Objects.Changed); n != 0 {
		t.Errorf("diff 0 1 objects = %+v, want none: the kind was not read in generation 1", d.Objects)
	}

	// The other direction, and across the skipped generation.
	d, err = h.eng.Diff(t.Context(), "web-07", 1, 2, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want = []v1alpha1.KindChange{{Kind: "Sysctl", From: v1alpha1.KindStateSkipped, To: v1alpha1.KindStateRead}}
	if diff := cmp.Diff(want, d.Kinds); diff != "" {
		t.Errorf("diff 1 2 kinds (-want +got):\n%s", diff)
	}
	if n := len(d.Objects.Added); n != 0 {
		t.Errorf("diff 1 2 objects = %+v, want none added", d.Objects)
	}

	// Two generations that both read the kind compare their objects, and
	// name no kind.
	d, err = h.eng.Diff(t.Context(), "web-07", 0, 2, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Kinds) != 0 || !slices.Equal(d.Objects.Changed, []string{"Sysctl/vm.swappiness"}) {
		t.Errorf("diff 0 2 = kinds %+v, objects %+v; want the changed object and no kind", d.Kinds, d.Objects)
	}

	hist, err := h.eng.History(t.Context(), "web-07", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := hist.Generations[1].Summary; !strings.Contains(got, "Sysctl now skipped (needs root)") || strings.Contains(got, "removed") {
		t.Errorf("history summary of generation 1 = %q", got)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"slices"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/discovery"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

// userTarget is a target declared to run without sudo.
func userTarget(name string) targets.Target {
	tg := target(name, nil)
	tg.Connector.Privilege = targets.PrivilegeUser
	return tg
}

// noRootStream is what a host prints to a script run as the login user:
// sshd -T and some kernel parameters cannot be read, the rest can.
func noRootStream(kindErrors ...testutil.KindError) fake.Response {
	facts := testutil.DropFact(testutil.DebianFacts("web-07"), discovery.FactSSHPermitRootLogin)
	if kindErrors == nil {
		kindErrors = []testutil.KindError{{Kind: "Sysctl", Scope: "sysctl -a", Message: "1 parameter(s) could not be read: permission denied"}}
	}
	return fake.Response{
		Stdout: testutil.Stream{
			Facts:      facts,
			Errors:     [][2]string{{discovery.FactSSHPermitRootLogin, "permission denied"}},
			Objects:    []testutil.Object{sysctl("vm.swappiness", "60")},
			KindErrors: kindErrors,
		}.Bytes(),
		Privilege: connector.PrivilegeUser,
	}
}

func allExpected(errs []v1alpha1.PassError) bool {
	for _, e := range errs {
		if !e.Expected {
			return false
		}
	}
	return len(errs) > 0
}

func noneExpected(errs []v1alpha1.PassError) bool {
	for _, e := range errs {
		if e.Expected {
			return false
		}
	}
	return len(errs) > 0
}

func TestDeclaredUserTargetGapsAreExpected(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = sysctlKinds(t)
	h.host("web-07", noRootStream(), noRootStream())
	tg := userTarget("web-07")

	first := h.discoverFull(t, tg)
	if first.Result != v1alpha1.PassChanged || first.Generation == nil || *first.Generation != 0 || first.Privilege != "user" {
		t.Fatalf("first pass = %+v, want changed, generation 0, privilege user", first)
	}
	if len(first.Errors) != 2 || !allExpected(first.Errors) {
		t.Errorf("errors = %+v, want the two gaps, both expected", first.Errors)
	}
	if c := first.Coverage; c == nil || !slices.Contains(c.KindsRead, "Sysctl") || len(c.KindsFailed)+len(c.KindsSkipped) != 0 {
		t.Errorf("coverage = %+v, want Sysctl read: it printed objects", c)
	}
	for _, c := range h.fake.Calls() {
		if c.Sudo != connector.SudoNever {
			t.Errorf("a script ran with sudo mode %v; a user target never tries sudo", c.Sudo)
		}
	}

	second := h.discoverFull(t, tg)
	if second.Result != v1alpha1.PassUnchanged || second.Generation != nil || !allExpected(second.Errors) {
		t.Errorf("second pass = %+v, want unchanged with expected gaps", second)
	}

	g, err := h.store.Generation(t.Context(), "web-07", 0)
	if err != nil {
		t.Fatal(err)
	}
	if g.Status != "complete" {
		t.Errorf("generation 0 status = %s, want complete", g.Status)
	}
	hist, err := h.eng.History(t.Context(), "web-07", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range hist.Passes {
		if !allExpected(p.Errors) || p.Privilege != "user" {
			t.Errorf("history pass = %+v, want privilege user and every error expected", p)
		}
	}
	st, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if st.Spec.Connector.Privilege != v1alpha1.PrivilegeUser {
		t.Errorf("spec.connector.privilege = %q, want user", st.Spec.Connector.Privilege)
	}
	if lp := st.Status.LastPass; lp == nil || lp.Result != v1alpha1.PassUnchanged || lp.Privilege != "user" || !allExpected(lp.Errors) {
		t.Errorf("last pass = %+v, want unchanged, privilege user, gaps listed as expected", lp)
	}
}

func TestUnexpectedErrorOnUserTargetIsPartial(t *testing.T) {
	h := newHarness(t)
	h.host("web-07", noRootStream(
		testutil.KindError{Kind: "Sysctl", Scope: "sysctl -a", Message: "1 parameter(s) could not be read: permission denied"},
		testutil.KindError{Kind: "Sysctl", Scope: "/etc/sysctl.d/x.conf", Message: "not a regular file"},
	))
	res := h.discoverFull(t, userTarget("web-07"))
	if res.Result != v1alpha1.PassPartial {
		t.Fatalf("result = %s, want partial: one error is not a privilege gap", res.Result)
	}
	var expected, other int
	for _, e := range res.Errors {
		if e.Expected {
			expected++
		} else {
			other++
		}
	}
	if expected != 2 || other != 1 {
		t.Errorf("errors = %+v, want two expected gaps and one other error", res.Errors)
	}
}

func TestPermissionGapOnRootTargetIsPartial(t *testing.T) {
	h := newHarness(t)
	// sudo -n was refused: the script fell back to the login user.
	h.host("web-07", noRootStream())
	res := h.discoverFull(t, target("web-07", nil))
	if res.Result != v1alpha1.PassPartial || res.Privilege != "user" {
		t.Fatalf("result = %s, privilege %s; want partial, user", res.Result, res.Privilege)
	}
	if !noneExpected(res.Errors) {
		t.Errorf("errors = %+v, want gaps that are not expected: the target expects root", res.Errors)
	}
	if c := h.fake.Calls(); len(c) != 1 || c[0].Sudo != connector.SudoIfPermitted {
		t.Errorf("calls = %+v, want one script under sudo when permitted", c)
	}
	st, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if st.Spec.Connector.Privilege != v1alpha1.PrivilegeRoot {
		t.Errorf("spec.connector.privilege = %q, want root by default", st.Spec.Connector.Privilege)
	}
}

func TestUserTargetLoggedInAsRootExpectsNoGap(t *testing.T) {
	h := newHarness(t)
	resp := noRootStream()
	resp.Privilege = connector.PrivilegeRoot
	h.host("web-07", resp)
	res := h.discoverFull(t, userTarget("web-07"))
	if res.Result != v1alpha1.PassPartial || !noneExpected(res.Errors) {
		t.Errorf("result = %s, errors = %+v; want partial: a script that ran as root has no gap to expect", res.Result, res.Errors)
	}
}

func TestSkippedKindKeepsNoObjects(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = sysctlKinds(t)
	skipped := noRootStream(testutil.KindError{Kind: "Sysctl", Scope: "", Message: "permission denied"})
	// The host printed no Sysctl object this time.
	skipped.Stdout = testutil.Stream{
		Facts:      testutil.DropFact(testutil.DebianFacts("web-07"), discovery.FactSSHPermitRootLogin),
		Errors:     [][2]string{{discovery.FactSSHPermitRootLogin, "permission denied"}},
		KindErrors: []testutil.KindError{{Kind: "Sysctl", Scope: "", Message: "permission denied"}},
	}.Bytes()
	h.host("web-07", inventory(sysctl("vm.swappiness", "60")), skipped)

	// Read as root first, then declared to run without sudo.
	if first := h.discoverFull(t, target("web-07", nil)); first.Generation == nil {
		t.Fatalf("first pass = %+v, want generation 0", first)
	}
	res := h.discoverFull(t, userTarget("web-07"))
	if res.Result != v1alpha1.PassChanged || !allExpected(res.Errors) {
		t.Fatalf("pass = %+v, want changed with only expected gaps", res)
	}
	if c := res.Coverage; c == nil || !slices.Equal(c.KindsSkipped, []string{"Sysctl"}) || slices.Contains(c.KindsRead, "Sysctl") || len(c.KindsFailed) != 0 {
		t.Errorf("coverage = %+v, want Sysctl skipped", c)
	}
	// The object is gone from the generation, but it is not listed as
	// removed: the kind change says why.
	if res.Objects == nil || len(res.Objects.Removed)+len(res.Objects.Added)+len(res.Objects.Changed) != 0 {
		t.Errorf("objects = %+v, want no object listed for the skipped kind", res.Objects)
	}
	wantKinds := []v1alpha1.KindChange{{Kind: "Sysctl", From: v1alpha1.KindStateRead, To: v1alpha1.KindStateSkipped}}
	if !slices.Equal(res.Kinds, wantKinds) {
		t.Errorf("kinds = %+v, want %+v", res.Kinds, wantKinds)
	}
	g, err := h.store.Generation(t.Context(), "web-07", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Objects) != 0 || !slices.Equal(g.Observation.KindsSkipped, []string{"Sysctl"}) {
		t.Errorf("generation 1: objects %v, kindsSkipped %v; want none and Sysctl", keys(g.Objects), g.Observation.KindsSkipped)
	}
	st, err := h.eng.GetTarget(t.Context(), "web-07")
	if err != nil {
		t.Fatal(err)
	}
	if c := st.Status.Coverage; c == nil || !slices.Equal(c.KindsSkipped, []string{"Sysctl"}) {
		t.Errorf("target show coverage = %+v, want Sysctl skipped", c)
	}
}

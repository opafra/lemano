// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/connector"
	"github.com/opafra/lemano/internal/connector/fake"
	"github.com/opafra/lemano/internal/targets"
	"github.com/opafra/lemano/internal/testutil"
)

const unsafeFolderMessage = "not read: a folder every user can change"

// gapStream is a pass that read one object and could not read the files
// named in errs, each as the host's content script reports it.
func gapStream(errs ...testutil.KindError) fake.Response {
	return fake.Response{
		Privilege: connector.PrivilegeRoot,
		Stdout: testutil.Stream{
			Facts:      testutil.DebianFacts("web-07"),
			Objects:    []testutil.Object{sysctl("vm.swappiness", "60")},
			KindErrors: errs,
		}.Bytes(),
	}
}

func unsafeFile(path string) testutil.KindError {
	return testutil.KindError{Kind: "Sysctl", Scope: path, Message: unsafeFolderMessage}
}

func acceptingTarget(entries ...targets.AcceptNotRead) targets.Target {
	tg := target("web-07", nil)
	tg.Discovery.AcceptNotRead = entries
	return tg
}

func TestAcceptedNotReadLeavesThePassComplete(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = sysctlKinds(t)
	files := []testutil.KindError{unsafeFile("/etc/app/a"), unsafeFile("/etc/app/b")}
	h.host("web-07", gapStream(files...), gapStream(files...), gapStream(append(files, unsafeFile("/etc/new/c"))...),
		gapStream(testutil.KindError{Kind: "Sysctl", Scope: "/etc/gone", Message: "no longer exists"}))

	// By default every reason makes the pass partial, with its reason.
	res := h.discoverFull(t, target("web-07", nil))
	if res.Result != v1alpha1.PassPartial {
		t.Fatalf("no entry: result %s, want partial", res.Result)
	}
	for _, e := range res.Errors {
		if e.Reason != "unsafeFolder" || e.Accepted {
			t.Errorf("no entry: error %+v, want reason unsafeFolder, not accepted", e)
		}
	}

	// With the entry: complete, and every file still listed.
	tg := acceptingTarget(targets.AcceptNotRead{Reason: "unsafeFolder", Paths: []string{"/etc/app"}})
	res = h.discoverFull(t, tg)
	if res.Result == v1alpha1.PassPartial {
		t.Fatalf("with the entry: result %s, want complete", res.Result)
	}
	if len(res.Errors) != 2 {
		t.Fatalf("with the entry: errors %+v, want both files listed", res.Errors)
	}
	for _, e := range res.Errors {
		if e.Reason != "unsafeFolder" || !e.Accepted {
			t.Errorf("with the entry: error %+v, want accepted unsafeFolder", e)
		}
	}

	// The same reason in a folder the entry does not cover is partial.
	res = h.discoverFull(t, tg)
	if res.Result != v1alpha1.PassPartial {
		t.Fatalf("new folder: result %s, want partial", res.Result)
	}
	var open []string
	for _, e := range res.Errors {
		if !e.Accepted {
			open = append(open, e.Scope)
		}
	}
	if len(open) != 1 || open[0] != "/etc/new/c" {
		t.Errorf("new folder: not accepted %v, want only /etc/new/c", open)
	}

	// A file that vanished between listing and reading is not a gap.
	res = h.discoverFull(t, target("web-07", nil))
	if res.Result == v1alpha1.PassPartial || len(res.Errors) != 1 || res.Errors[0].Reason != "vanished" || !res.Errors[0].Accepted {
		t.Errorf("vanished: result %s, errors %+v; want complete, listed as vanished", res.Result, res.Errors)
	}
}

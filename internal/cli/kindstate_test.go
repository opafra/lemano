// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func kindDiff() *v1alpha1.Diff {
	return &v1alpha1.Diff{
		Target: "nosudo", From: 1, To: 2,
		FromTargetUID: "uid", ToTargetUID: "uid",
		Facts: []v1alpha1.FactChange{},
		Kinds: []v1alpha1.KindChange{
			{Kind: "Package", From: v1alpha1.KindStateUnsupported, To: v1alpha1.KindStateRead},
			{Kind: "Sysctl", From: v1alpha1.KindStateSkipped, To: v1alpha1.KindStateRead},
		},
		Objects: v1alpha1.ObjectDiff{Added: []string{}, Removed: []string{}, Changed: []string{"User/alice"}},
	}
}

func TestDiffNamesKindsNotCompared(t *testing.T) {
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) { return kindDiff(), nil }}
	code, stdout, _ := run(t, fc, "diff", "nosudo", "1", "2")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	for _, want := range []string{
		"Kinds not compared:",
		"  Package: not supported on this host in generation 1, read in generation 2\n",
		"  Sysctl: skipped (needs root) in generation 1, read in generation 2\n",
		"  ~ User/alice\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}

	// JSON carries the same.
	code, stdout, _ = run(t, fc, "diff", "nosudo", "1", "2", "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	var got struct {
		Kinds []struct{ Kind, From, To string }
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, stdout)
	}
	if len(got.Kinds) != 2 || got.Kinds[1].Kind != "Sysctl" || got.Kinds[1].From != "skipped" || got.Kinds[1].To != "read" {
		t.Errorf("json kinds = %+v", got.Kinds)
	}
}

func TestDiffWithoutKindChangesSaysNothingOfKinds(t *testing.T) {
	d := kindDiff()
	d.Kinds = nil
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) { return d, nil }}
	_, stdout, _ := run(t, fc, "diff", "nosudo", "1", "2")
	if strings.Contains(stdout, "Kinds not compared") {
		t.Errorf("stdout mentions kinds:\n%s", stdout)
	}
	_, stdout, _ = run(t, fc, "diff", "nosudo", "1", "2", "-o", "json")
	if strings.Contains(stdout, `"kinds"`) {
		t.Errorf("json has a kinds member:\n%s", stdout)
	}
}

func TestGetTargetNamesUnsupportedKinds(t *testing.T) {
	tg := &v1alpha1.Target{
		Metadata: v1alpha1.ObjectMeta{Name: "arch-01"},
		Spec:     v1alpha1.TargetSpec{Connector: v1alpha1.ConnectorSpec{Host: "10.0.0.9"}},
		Status: &v1alpha1.TargetStatus{
			LastPass: &v1alpha1.PassSummary{ID: "pass-1", Result: v1alpha1.PassUnchanged},
			Coverage: &v1alpha1.Coverage{KindsRead: []string{"Sysctl"}, KindsFailed: []string{}, KindsUnsupported: []string{"Package"}},
		},
	}
	fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) { return tg, nil }}
	code, stdout, _ := run(t, fc, "target", "show", "arch-01")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	for _, want := range []string{"kinds not supported: Package", "Package: not supported on this host\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "read error") {
		t.Errorf("an unsupported kind is no read error:\n%s", stdout)
	}
}

func TestDiscoverNoteNamesKinds(t *testing.T) {
	gen := int64(1)
	fc := &fakeClient{t: t, discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		return &v1alpha1.DiscoverResponse{Run: "run-1", Results: []v1alpha1.DiscoverResult{{
			Target: "arch-01", PassID: "pass-1", Result: v1alpha1.PassChanged, Generation: &gen, Privilege: "root",
			Kinds:    []v1alpha1.KindChange{{Kind: "Sysctl", From: v1alpha1.KindStateRead, To: v1alpha1.KindStateSkipped}},
			Coverage: &v1alpha1.Coverage{KindsRead: []string{}, KindsFailed: []string{}, KindsUnsupported: []string{"Package"}},
		}}}, nil
	}}
	code, stdout, stderr := run(t, fc, "discover", "arch-01")
	if code != ExitOK {
		t.Fatalf("exit code = %d, stderr %q", code, stderr)
	}
	for _, want := range []string{"Sysctl: read -> skipped (needs root)", "not supported: Package"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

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
	code, stdout, _ := run(t, fc, "get", "target", "arch-01")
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

func TestDiscoverNoteNamesUnsupportedKinds(t *testing.T) {
	gen := int64(0)
	fc := &fakeClient{t: t, discover: func(v1alpha1.DiscoverRequest) (*v1alpha1.DiscoverResponse, error) {
		return &v1alpha1.DiscoverResponse{Run: "run-1", Results: []v1alpha1.DiscoverResult{{
			Target: "arch-01", PassID: "pass-1", Result: v1alpha1.PassChanged, Generation: &gen, Privilege: "root",
			Coverage: &v1alpha1.Coverage{KindsRead: []string{}, KindsFailed: []string{}, KindsUnsupported: []string{"Package"}},
		}}}, nil
	}}
	code, stdout, stderr := run(t, fc, "discover", "arch-01")
	if code != ExitOK {
		t.Fatalf("exit code = %d, stderr %q", code, stderr)
	}
	if want := "first discovery; not supported: Package"; !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
}

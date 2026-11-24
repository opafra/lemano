// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestTargetListSelector(t *testing.T) {
	var sel string
	fc := &fakeClient{t: t, targets: func(r v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
		sel = r.Selector
		return &v1alpha1.TargetList{Items: []v1alpha1.Target{}}, nil
	}}
	code, _, stderr := run(t, fc, "target", "list", "-l", "env=prod")
	if code != ExitOK || sel != "env=prod" {
		t.Errorf("exit code %d, selector %q; stderr: %s", code, sel, stderr)
	}
}

func TestTargetShowUsage(t *testing.T) {
	for _, args := range [][]string{
		{"target", "show"},
		{"target", "show", "a", "b"},
		{"target", "show", "web-07", "-l", "env=prod"},
		{"target", "list", "web-07"},
	} {
		code, _, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage {
			t.Errorf("%v: exit code %d, want %d; stderr: %s", args, code, ExitUsage, strings.TrimSpace(stderr))
		}
	}
}

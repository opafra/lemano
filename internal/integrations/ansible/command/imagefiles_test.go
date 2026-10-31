// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

// The files of the image come from the pass's volatile values, which are
// never stored.
func TestHostResultImageFiles(t *testing.T) {
	r := hostResult("web1", v1alpha1.DiscoverResult{Target: "web1", Result: v1alpha1.PassUnchanged, Volatile: &v1alpha1.Volatile{
		Objects: map[string]map[string]any{
			"File//etc/b.conf": {"birthTime": float64(10), "beforeFirstBoot": true},
			"File//etc/a.conf": {"birthTime": float64(10), "beforeFirstBoot": true},
			"File//etc/new":    {"birthTime": float64(99)},
			"File//etc/hosts":  {"mtime": float64(5)},
		},
	}})
	if diff := cmp.Diff([]string{"/etc/a.conf", "/etc/b.conf"}, r.ImageFiles); diff != "" || !r.BirthTimes {
		t.Errorf("image files (-want +got):\n%s\nbirth times %v", diff, r.BirthTimes)
	}
	none := hostResult("web1", v1alpha1.DiscoverResult{Target: "web1", Result: v1alpha1.PassUnchanged})
	if none.ImageFiles != nil || none.BirthTimes {
		t.Errorf("no volatile values: %+v", none)
	}
}

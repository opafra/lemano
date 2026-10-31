// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// The system-image rule: with the time of the first boot, what was first
// installed or created and last changed before it is counted, not
// listed; without evidence an upgrade or a copy keeps, it stays listed
// and says why it could not be explained.
func TestSystemImage(t *testing.T) {
	const boot = 1_757_275_620
	pkg := func(firstInstalled float64) v1alpha1.ObjectItem {
		st := map[string]any{"manual": true}
		if firstInstalled > 0 {
			st["firstInstalled"] = firstInstalled
		}
		return obj("Package", "p", st)
	}
	tests := []struct {
		name      string
		it        v1alpha1.ObjectItem
		firstBoot int64
		listed    bool
		reason    string
	}{
		{"package from the image", pkg(boot - 86400), boot, false, reasonImagePackage},
		{"package after the first boot", pkg(boot + 600), boot, true, reasonManual},
		{"package with no first-install time", pkg(0), boot, true, reasonManual + unexplainedPackage},
		{"package with no first boot", pkg(boot - 86400), 0, true, reasonManual},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listed, reason := meaningfulAt(&tt.it, nil, newExplainer(Explain{FirstBoot: tt.firstBoot}, nil))
			if listed != tt.listed || reason != tt.reason {
				t.Errorf("meaningfulAt = %v %q, want %v %q", listed, reason, tt.listed, tt.reason)
			}
		})
	}
	// A file: the check's fresh pass says, from the volatile times read on
	// the host, which files no package owns came with the image.
	file := obj("File", "/etc/x.conf", map[string]any{"type": "file", "ownership": "none"})
	image := map[string]bool{"/etc/x.conf": true}
	for _, tt := range []struct {
		name   string
		ex     Explain
		listed bool
		reason string
	}{
		{"file from the image", Explain{FirstBoot: boot, TimesRead: true, BirthTimes: true, ImageFiles: image}, false, reasonImageFile},
		{"file changed or made after the first boot", Explain{FirstBoot: boot, TimesRead: true, BirthTimes: true}, true, reasonUnowned},
		{"file system with no birth time", Explain{FirstBoot: boot, TimesRead: true}, true, reasonUnowned + unexplainedFile},
		{"no fresh pass", Explain{FirstBoot: boot, ImageFiles: image}, true, reasonUnowned + unexplainedNotRead},
		{"no first boot", Explain{TimesRead: true, BirthTimes: true, ImageFiles: image}, true, reasonUnowned},
	} {
		listed, reason := meaningfulAt(&file, nil, newExplainer(tt.ex, nil))
		if listed != tt.listed || reason != tt.reason {
			t.Errorf("%s: meaningfulAt = %v %q, want %v %q", tt.name, listed, reason, tt.listed, tt.reason)
		}
	}
	// Compare counts them by reason, and the folder rule still sees an
	// unexplained file as owned by no package.
	objs := &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{pkg(boot - 86400), pkg(boot + 600)}}
	objs.Items[1].ID = "q"
	hc := CompareExplained("web1", objs, nil, nil, "", ExplainFrom(&v1alpha1.Facts{FirstBoot: &v1alpha1.FirstBoot{Time: boot, Source: "machine-id"}}, nil))
	if hc.Counts.Forgotten != 1 || len(hc.NotListed) != 1 || hc.NotListed[0].Reason != reasonImagePackage {
		t.Errorf("forgotten %d, not listed %+v", hc.Counts.Forgotten, hc.NotListed)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

// The system-image rule: with the time of the first boot a fresh pass
// read, what was first installed or created and last changed before it
// is counted, not listed; without evidence an upgrade or a copy keeps, or
// without a fresh pass, it stays listed and says why it could not be
// explained.
func TestSystemImage(t *testing.T) {
	const boot = 1_757_275_620
	pkg := func(firstInstalled float64) v1alpha1.ObjectItem {
		st := map[string]any{"manual": true}
		if firstInstalled > 0 {
			st["firstInstalled"] = firstInstalled
		}
		return obj("Package", "p", st)
	}
	read := func(firstBoot int64) Explain { return Explain{Image: true, TimesRead: true, FirstBoot: firstBoot} }
	file := obj("File", "/etc/x.conf", map[string]any{"type": "file", "ownership": "none"})
	image := map[string]bool{"/etc/x.conf": true}
	tests := []struct {
		name   string
		it     v1alpha1.ObjectItem
		ex     Explain
		listed bool
		reason string
	}{
		{"package from the image", pkg(boot - 86400), read(boot), false, reasonImagePackage},
		{"package after the first boot", pkg(boot + 600), read(boot), true, reasonManual},
		{"package with no first-install time", pkg(0), read(boot), true, reasonManual + unexplainedPackage},
		{"package with no first boot", pkg(boot - 86400), read(0), true, reasonManual},
		{"package with no fresh pass", pkg(boot - 86400), Explain{Image: true}, true, reasonManual + unexplainedNotRead},
		{"package without the image rule", pkg(boot - 86400), Explain{}, true, reasonManual},
		{"file from the image", file, Explain{Image: true, TimesRead: true, FirstBoot: boot, BirthTimes: true, ImageFiles: image}, false, reasonImageFile},
		{"file changed or made after the first boot", file, Explain{Image: true, TimesRead: true, FirstBoot: boot, BirthTimes: true}, true, reasonUnowned},
		{"file system with no birth time", file, read(boot), true, reasonUnowned + unexplainedFile},
		{"file with no fresh pass", file, Explain{Image: true}, true, reasonUnowned + unexplainedNotRead},
		{"file with no first boot", file, Explain{Image: true, TimesRead: true, BirthTimes: true, ImageFiles: image}, true, reasonUnowned},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			listed, reason := meaningfulAt(&tt.it, nil, newExplainer(tt.ex, nil))
			if listed != tt.listed || reason != tt.reason {
				t.Errorf("meaningfulAt = %v %q, want %v %q", listed, reason, tt.listed, tt.reason)
			}
		})
	}
	// Compare counts them by reason.
	objs := &v1alpha1.ObjectList{Target: "web1", Items: []v1alpha1.ObjectItem{pkg(boot - 86400), pkg(boot + 600)}}
	objs.Items[1].ID = "q"
	hc := CompareExplained("web1", objs, nil, nil, "", read(boot))
	if hc.Counts.Forgotten != 1 || len(hc.NotListed) != 1 || hc.NotListed[0].Reason != reasonImagePackage {
		t.Errorf("forgotten %d, not listed %+v", hc.Counts.Forgotten, hc.NotListed)
	}
}

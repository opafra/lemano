// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestTimeLimitText(t *testing.T) {
	cpus := int64(2)
	got := timeLimitText(v1alpha1.PassTimeLimit{
		Limit: "10m0s", Setting: "spec.timeouts.pass", KindsNotRead: []string{"File"}, KindsRead: 12,
		FilesRead: 820, FilesNotRead: 680, CPUs: &cpus, LoadAverage: []float64{8.12, 6.5, 4},
	})
	want := "the pass time limit (10m0s) ran out; what was read is kept: 12 of 13 kinds, the content of 820 of 1500 files; " +
		"not read: File; the host has 2 processors, load average 8.12, 6.50, 4.00. The next pass reads the rest; to read it all in one pass, raise spec.timeouts.pass in the target file"
	if got != want {
		t.Errorf("text:\n%s\nwant:\n%s", got, want)
	}
}

// A CPU quota lower than the host's processors is what the pass had.
func TestTimeLimitTextCPULimit(t *testing.T) {
	six, two, eight := int64(6), int64(2), int64(8)
	for _, tc := range []struct {
		name       string
		cpus, caps *int64
		want       string
	}{
		{"capped", &six, &two, "; the host allows 2 of its 6 processors."},
		{"a quota above the processors", &six, &eight, "; the host has 6 processors."},
		{"a quota at the processors", &six, &six, "; the host has 6 processors."},
		{"no quota", &six, nil, "; the host has 6 processors."},
		{"no count", nil, &two, "; the host allows 2 processors."},
		{"neither", nil, nil, "; not read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := timeLimitText(v1alpha1.PassTimeLimit{Limit: "10m0s", Setting: "s", KindsNotRead: []string{"File"}, KindsRead: 1, CPUs: tc.cpus, CPULimit: tc.caps})
			if !strings.Contains(got, tc.want) {
				t.Errorf("text %q lacks %q", got, tc.want)
			}
			if tc.name == "neither" && strings.Contains(got, "processors") {
				t.Errorf("text %q names processors", got)
			}
		})
	}
}

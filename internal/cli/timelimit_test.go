// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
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

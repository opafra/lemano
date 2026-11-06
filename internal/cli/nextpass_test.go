// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestNextPass(t *testing.T) {
	now := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { v := now.Add(d); return &v }
	for _, tt := range []struct {
		name string
		s    *v1alpha1.Schedule
		want string
	}{
		{"before the first pass", &v1alpha1.Schedule{}, "-"},
		{"ahead", &v1alpha1.Schedule{NextPassDue: at(42 * time.Minute)}, "in 42m"},
		{"due, inside the slack", &v1alpha1.Schedule{NextPassDue: at(-3 * time.Minute)}, "due"},
		{"overdue", &v1alpha1.Schedule{NextPassDue: at(-3 * time.Hour), Overdue: true}, "overdue 3h"},
	} {
		if got := nextPass(tt.s, now); got != tt.want {
			t.Errorf("%s: nextPass = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestNotReadLinePackageCheck(t *testing.T) {
	got := notReadLine(v1alpha1.SourceNotRead{
		Kind: "File", Source: "/etc/default/ssh", PassID: "pass-1", Kept: v1alpha1.KeptPackageCheck,
		Objects: []string{"File//etc/default/ssh"},
	})
	if !strings.Contains(got, "not checked against its package") || strings.Contains(got, "permission denied") {
		t.Errorf("line = %q", got)
	}
}

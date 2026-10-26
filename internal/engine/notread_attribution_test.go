// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/testutil"
)

// TestFileListedNotReadShowsWhatWasSeen: a file that can be listed and not
// read keeps its content fields, but what the pass did see still counts:
// a mode that changed shows as the only changed field, and the change is
// attributed like any other.
func TestFileListedNotReadShowsWhatWasSeen(t *testing.T) {
	h := newBuiltinHarness(t)
	crontab := []byte("17 * * * * root run-parts /etc/cron.hourly\n")
	h.host("web-07",
		asUser(inventory(builtinFile("/etc/crontab", crontab))),
		asUser(contentResponse(testutil.Content{Path: "/etc/crontab", Data: crontab})),
		unreadableCrontab("0600", len(crontab)),
		// The mode's change is attributed: the host's logs are read.
		asUser(evidenceResponse(time.Now(), "")),
	)
	tg := userTarget("web-07")
	h.discoverFull(t, tg)
	second := h.discoverFull(t, tg)
	if second.Generation == nil || *second.Generation != 1 {
		t.Fatalf("second pass = %+v, want generation 1: the mode changed", second)
	}

	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []v1alpha1.FieldChange{{Path: "/status/mode", Op: v1alpha1.FieldReplace, From: []byte(`"0644"`), To: []byte(`"0600"`)}}
	if got := d.Objects.Fields["File//etc/crontab"]; !cmp.Equal(got, want) {
		t.Errorf("diff fields = %+v, want only the mode", got)
	}
	if len(d.Attribution) != 1 || d.Attribution[0].ID != "File//etc/crontab" {
		t.Errorf("diff attribution = %+v, want the crontab's mode change attributed", d.Attribution)
	}
}

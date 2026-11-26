// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func TestStateShowEscapesTexts(t *testing.T) {
	d := sampleDetail()
	d.Item.Notes = []string{"n" + hostile[0]}
	d.Item.Problems = []string{"p" + hostile[1]}
	d.Item.Conditions = []v1alpha1.ObjectCondition{{Type: "Odd", Status: v1alpha1.ConditionUnknown, Reason: "R", Message: "m" + hostile[0]}}
	d.Baseline.Fields = []v1alpha1.FieldChange{{Path: hostile[2], Op: v1alpha1.FieldRemove}}
	fc := &fakeClient{t: t, object: func(v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) { return d, nil }}
	code, out, stderr := run(t, fc, "state", "show", "web-07", "Cron/root/abc")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	assertPlainNames(t, out)
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "File /etc/shadow") {
			t.Errorf("a text made a line of its own: %q", line)
		}
	}
}

func TestCauseTextEscapes(t *testing.T) {
	for _, a := range []v1alpha1.GroupAttribution{
		{Confidence: v1alpha1.ConfidencePackage, User: hostile[0], Program: hostile[1], Source: hostile[2]},
		{Confidence: v1alpha1.ConfidencePackage, Program: hostile[0], Source: hostile[1] + hostile[2]},
		{Confidence: v1alpha1.ConfidenceEvidence, User: hostile[0], Source: hostile[1] + hostile[2]},
		{Confidence: v1alpha1.ConfidenceRun, Source: hostile[0], Run: hostile[1], Note: hostile[2]},
	} {
		out := causeText(a)
		for _, bad := range []string{"\x1b", "\x07", "\n"} {
			if strings.Contains(out, bad) {
				t.Errorf("causeText(%+v) holds %q: %q", a, bad, out)
			}
		}
	}
}

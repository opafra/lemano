// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
)

const keyedHash = "hmac-sha256:0123456789abcdef"

func sampleDetail() *v1alpha1.ObjectDetail {
	gen := int64(3)
	return &v1alpha1.ObjectDetail{
		Item: v1alpha1.ObjectItem{
			Target: "web-07", Generation: &gen, Kind: "Cron", ID: "root/abc",
			Conditions: []v1alpha1.ObjectCondition{
				{Type: "RunsAsRoot", Status: v1alpha1.ConditionTrue},
				{Type: "Odd", Status: v1alpha1.ConditionUnknown, Reason: "EvaluationError", Message: "no such key"},
			},
			Notes: []string{"runs every night"},
			Status: map[string]any{
				"user":     "root",
				"command":  keyedHash,
				"schedule": "30 2 * * *",
				"hours":    []any{int64(2), int64(14)},
				"limits":   map[string]any{"nice": int64(5), "who": "ops"},
			},
		},
		Sensitive: []string{"/status/command"},
		Baseline: &v1alpha1.ObjectBaseline{Generation: 1, State: v1alpha1.ObjectChanged, Fields: []v1alpha1.FieldChange{
			{Path: "/status/schedule", Op: v1alpha1.FieldReplace, From: json.RawMessage(`"0 2 * * *"`), To: json.RawMessage(`"30 2 * * *"`)},
			{Path: "/status/limits/nice", Op: v1alpha1.FieldReplace, From: json.RawMessage(`10`), To: json.RawMessage(`5`)},
			{Path: "/status/shell", Op: v1alpha1.FieldRemove, From: json.RawMessage(`"sh"`)},
		}},
	}
}

func TestStateShowBlock(t *testing.T) {
	var req v1alpha1.ObjectRequest
	fc := &fakeClient{t: t, object: func(r v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) {
		req = r
		return sampleDetail(), nil
	}}
	code, out, stderr := run(t, fc, "state", "show", "web-07", "Cron/root/abc", "-g", "3")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if req.Name != "web-07" || req.Address != "Cron/root/abc" || req.Generation == nil || *req.Generation != 3 {
		t.Errorf("request = %+v", req)
	}
	want := `# Cron/root/abc: generation 3 of web-07
# baseline (generation 1): changed
~ Cron "root/abc" {
      command  = (sensitive value)
      hours    = [
          2,
          14,
      ]
~     limits   = {
~         nice = 5
          who  = "ops"
~     }
~     schedule = "30 2 * * *"
      user     = "root"
~ }
# condition: RunsAsRoot
# cannot judge Odd: EvaluationError: no such key
# note: runs every night
# in the baseline, not now: /status/shell
`
	if diff := cmp.Diff(want, out); diff != "" {
		t.Errorf("output (-want +got):\n%s", diff)
	}
	if strings.Contains(out, keyedHash) {
		t.Errorf("a sensitive value is printed:\n%s", out)
	}
}

func TestStateShowObjectNotInBaseline(t *testing.T) {
	d := sampleDetail()
	d.Baseline = &v1alpha1.ObjectBaseline{Generation: 1, State: v1alpha1.ObjectAdded}
	fc := &fakeClient{t: t, object: func(v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) { return d, nil }}
	_, out, _ := run(t, fc, "state", "show", "web-07", "Cron/root/abc")
	if !strings.Contains(out, "# baseline (generation 1): not in the baseline\n") {
		t.Errorf("no baseline line:\n%s", out)
	}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if !strings.HasPrefix(l, "#") && !strings.HasPrefix(l, "+ ") {
			t.Errorf("line %q lacks the + mark of an object the baseline does not have", l)
		}
	}
}

func TestStateShowFileContent(t *testing.T) {
	gen := int64(0)
	for _, tc := range []struct {
		content *v1alpha1.ObjectContent
		want    string
	}{
		{&v1alpha1.ObjectContent{Reason: v1alpha1.ContentNotShownRestricted}, "# content: not shown: the file may hold secrets, it is not world-readable"},
		{&v1alpha1.ObjectContent{}, "# content: not printed here; lemano diff shows how it changed"},
	} {
		d := &v1alpha1.ObjectDetail{Content: tc.content, Item: v1alpha1.ObjectItem{
			Target: "web-07", Generation: &gen, Kind: "File", ID: "/etc/app.conf",
			Status: map[string]any{"mode": "0600", "sha256": "abc"},
		}}
		fc := &fakeClient{t: t, object: func(v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) { return d, nil }}
		_, out, _ := run(t, fc, "state", "show", "web-07", "File//etc/app.conf")
		if !strings.Contains(out, tc.want+"\n") || !strings.Contains(out, `File "/etc/app.conf" {`) {
			t.Errorf("output lacks %q:\n%s", tc.want, out)
		}
	}
}

func TestStateShowStructured(t *testing.T) {
	fc := &fakeClient{t: t, object: func(v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) { return sampleDetail(), nil }}
	code, out, stderr := run(t, fc, "state", "show", "web-07", "Cron/root/abc", "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	var back v1alpha1.ObjectItem
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if back.Kind != "Cron" || back.Target != "web-07" || back.Status["command"] != keyedHash || back.Status["user"] != "root" {
		t.Errorf("item = %+v, want the object as stored", back)
	}
	if _, _, yml := run(t, fc, "state", "show", "web-07", "Cron/root/abc", "-o", "yaml"); yml != "" {
		t.Errorf("yaml output left a message: %q", yml)
	}
}

func TestStateShowRefusals(t *testing.T) {
	for _, args := range [][]string{
		{"state", "show"},
		{"state", "show", "web-07"},
		{"state", "show", "web-07", "Package/x", "extra"},
		{"state", "show", "web-07", "Package/x", "-g", "-1"},
		{"state", "show", "web-07", "Package/x", "-o", "xml"},
	} {
		code, _, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage {
			t.Errorf("%v: exit code %d, want %d; stderr: %s", args, code, ExitUsage, stderr)
		}
	}
}

func TestStateShowUnknownAddress(t *testing.T) {
	fc := &fakeClient{t: t, object: func(v1alpha1.ObjectRequest) (*v1alpha1.ObjectDetail, error) {
		return nil, &v1alpha1.Error{Reason: v1alpha1.ReasonInvalid,
			Message: "generation 3 of web-07 has no object \"Package/nope\": list the objects with: lemano state list web-07"}
	}}
	code, _, stderr := run(t, fc, "state", "show", "web-07", "Package/nope")
	if code != ExitUsage || !strings.Contains(stderr, "lemano state list web-07") {
		t.Errorf("exit code %d, stderr %q; want a usage error that names state list", code, stderr)
	}
}

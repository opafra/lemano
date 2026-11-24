// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func sampleState() *v1alpha1.StateList {
	cpus := int64(2)
	return &v1alpha1.StateList{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindStateList},
		Target:   "web-07", Generation: 3,
		Facts: &v1alpha1.Facts{Hostname: "web-07", Family: "debian", CPUs: &cpus},
		Items: []v1alpha1.ObjectItem{
			{Kind: "Package", ID: "nginx", Conditions: []v1alpha1.ObjectCondition{}, Status: map[string]any{"version": "1.24.0"}},
			{Kind: "Sysctl", ID: "vm.swappiness", Conditions: []v1alpha1.ObjectCondition{}, Status: map[string]any{"live": "60"}},
		},
	}
}

func stateClient(t *testing.T, req *v1alpha1.StateRequest) *fakeClient {
	return &fakeClient{t: t, state: func(r v1alpha1.StateRequest) (*v1alpha1.StateList, error) {
		*req = r
		return sampleState(), nil
	}}
}

func TestStatePullYAMLByDefault(t *testing.T) {
	var req v1alpha1.StateRequest
	code, out, stderr := run(t, stateClient(t, &req), "state", "pull", "web-07")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if req.Name != "web-07" || req.Generation != nil {
		t.Errorf("request = %+v, want the latest generation of web-07", req)
	}
	if !strings.HasPrefix(out, "formatVersion: ") {
		t.Errorf("default output is not YAML with the format version first:\n%.200s", out)
	}
	for _, want := range []string{"kind: StateList", "target: web-07", "generation: 3", "hostname: web-07", "id: nginx", "version: 1.24.0"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestStatePullJSON(t *testing.T) {
	var req v1alpha1.StateRequest
	code, out, stderr := run(t, stateClient(t, &req), "state", "pull", "web-07", "-g", "3", "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if req.Generation == nil || *req.Generation != 3 {
		t.Errorf("request = %+v, want generation 3", req)
	}
	var back v1alpha1.StateList
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if back.Kind != v1alpha1.KindStateList || back.Target != "web-07" || back.Generation != 3 ||
		back.Facts == nil || back.Facts.Hostname != "web-07" || len(back.Items) != 2 {
		t.Errorf("document = %+v", back)
	}
}

func TestStatePullRefusals(t *testing.T) {
	for _, args := range [][]string{
		{"state", "pull"},
		{"state", "pull", "a", "b"},
		{"state", "pull", "web-07", "-g", "-3"},
		{"state", "pull", "web-07", "-o", "xml"},
	} {
		code, _, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage {
			t.Errorf("%v: exit code %d, want %d; stderr: %s", args, code, ExitUsage, stderr)
		}
	}
}

func TestStatePullAll(t *testing.T) {
	var req v1alpha1.StateRequest
	fc := stateClient(t, &req)
	if code, _, stderr := run(t, fc, "state", "pull", "web-07"); code != ExitOK || !req.Readable {
		t.Errorf("default: exit code %d, request %+v; stderr: %s", code, req, stderr)
	}
	if code, _, stderr := run(t, fc, "state", "pull", "web-07", "--all"); code != ExitOK || req.Readable {
		t.Errorf("--all: exit code %d, request %+v; stderr: %s", code, req, stderr)
	}
}

func TestStatePullSummary(t *testing.T) {
	fc := &fakeClient{t: t, state: func(v1alpha1.StateRequest) (*v1alpha1.StateList, error) {
		s := sampleState()
		s.Summary = &v1alpha1.StateSummary{
			Kinds: []v1alpha1.KindSummary{{Kind: "Sysctl", Listed: 1, Counted: 884, Rule: "no file sets them"}},
			All:   "lemano state pull web-07 --all",
		}
		return s, nil
	}}
	code, out, stderr := run(t, fc, "state", "pull", "web-07")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	i, j := strings.Index(out, "summary:"), strings.Index(out, "facts:")
	if i < 0 || j < i {
		t.Fatalf("the summary does not come before the facts:\n%s", out)
	}
	for _, want := range []string{"counted: 884", "rule: no file sets them", "all: lemano state pull web-07 --all"} {
		if !strings.Contains(out[i:j], want) {
			t.Errorf("summary lacks %q:\n%s", want, out[i:j])
		}
	}
}

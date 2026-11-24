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
			{Kind: "Sysctl", ID: "vm.swappiness", Conditions: []v1alpha1.ObjectCondition{{Type: "Held", Status: v1alpha1.ConditionTrue}}, Status: map[string]any{"live": "60"}},
		},
	}
}

// stateClient answers state pull with the sample state, or with the
// sample declaration, and records the request.
func stateClient(t *testing.T, req *v1alpha1.DeclarationRequest) *fakeClient {
	return &fakeClient{t: t,
		declare: func(r v1alpha1.DeclarationRequest) (*v1alpha1.Declaration, error) {
			*req = r
			return sampleDeclaration(), nil
		},
		state: func(r v1alpha1.StateRequest) (*v1alpha1.StateList, error) {
			req.Name, req.Generation = r.Name, r.Generation
			return sampleState(), nil
		},
	}
}

func TestStatePullYAMLByDefault(t *testing.T) {
	var req v1alpha1.DeclarationRequest
	code, out, stderr := run(t, stateClient(t, &req), "state", "pull", "web-07")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if req.Name != "web-07" || req.Generation != nil || req.Files || req.InlineLimit != v1alpha1.DefaultInlineLimit {
		t.Errorf("request = %+v, want the latest generation of web-07, content inline, the default limit", req)
	}
	if strings.Contains(out, "formatVersion") {
		t.Errorf("the declaration has a format version, and its apiVersion is its version:\n%.200s", out)
	}
	for _, want := range []string{"kind: Spec", "name: web-07", "# changed in generation 5 by alice (sudo)", "- kind: Package"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// JSON carries the data of the declaration and none of its comments.
func TestStatePullJSON(t *testing.T) {
	var req v1alpha1.DeclarationRequest
	code, out, stderr := run(t, stateClient(t, &req), "state", "pull", "web-07", "-g", "3", "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if req.Generation == nil || *req.Generation != 3 {
		t.Errorf("request = %+v, want generation 3", req)
	}
	var back v1alpha1.Declaration
	if strings.Contains(out, "formatVersion") {
		t.Errorf("the declaration has a format version:\n%.200s", out)
	}
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if back.Kind != v1alpha1.KindSpec || back.Metadata.Name != "web-07" || len(back.Spec.Resources) != 5 {
		t.Errorf("document = %+v", back)
	}
	if strings.Contains(out, "alice (sudo)") || strings.Contains(out, "Declaration of") {
		t.Errorf("JSON carries comments:\n%s", out)
	}
}

func TestStatePullRefusals(t *testing.T) {
	for _, args := range [][]string{
		{"state", "pull"},
		{"state", "pull", "a", "b"},
		{"state", "pull", "web-07", "-g", "-3"},
		{"state", "pull", "web-07", "-o", "xml"},
		{"state", "pull", "web-07", "--out", "a", "--out-dir", "b"},
		{"state", "pull", "web-07", "--all", "--out-dir", "b"},
		{"state", "pull", "web-07", "--all", "--inline-limit", "10"},
		{"state", "pull", "web-07", "--inline-limit", "-1"},
	} {
		code, _, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage {
			t.Errorf("%v: exit code %d, want %d; stderr: %s", args, code, ExitUsage, stderr)
		}
	}
}

// --all gives the observed record, with the conditions of an object in
// its status.
func TestStatePullAll(t *testing.T) {
	var req v1alpha1.DeclarationRequest
	code, out, stderr := run(t, stateClient(t, &req), "state", "pull", "web-07", "--all", "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	var back struct {
		Kind  string
		Items []struct {
			Kind   string
			Status struct {
				Conditions []v1alpha1.ObjectCondition
				Live       string
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if !strings.Contains(out, `"formatVersion"`) {
		t.Errorf("--all has no format version:\n%.200s", out)
	}
	if back.Kind != v1alpha1.KindStateList || len(back.Items) != 2 {
		t.Fatalf("document = %+v", back)
	}
	if c := back.Items[1].Status.Conditions; len(c) != 1 || c[0].Type != "Held" || c[0].Status != "True" || back.Items[1].Status.Live != "60" {
		t.Errorf("status of the second item = %+v, want its conditions in the Kubernetes shape", back.Items[1].Status)
	}
	if strings.Contains(out, `"conditions": [`) && strings.Index(out, `"conditions"`) < strings.Index(out, `"status"`) {
		t.Errorf("conditions come before the status:\n%s", out)
	}
}

// The flags reach the engine's request.
func TestStatePullFlags(t *testing.T) {
	var req v1alpha1.DeclarationRequest
	dir := t.TempDir()
	code, _, stderr := run(t, stateClient(t, &req), "state", "pull", "web-07", "--out-dir", dir+"/d", "--inline-limit", "100")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if !req.Files || req.InlineLimit != 100 {
		t.Errorf("request = %+v, want files and a limit of 100", req)
	}
}

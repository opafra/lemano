// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func sampleObjects() *v1alpha1.ObjectList {
	return &v1alpha1.ObjectList{Target: "web-07", Generation: 3, Items: []v1alpha1.ObjectItem{
		{Kind: "Sysctl", ID: "net.ipv4.ip_forward", Conditions: []v1alpha1.ObjectCondition{
			{Type: "LiveDiffersFromPersisted", Status: v1alpha1.ConditionTrue},
			{Type: "SetElsewhere", Status: v1alpha1.ConditionUnknown, Reason: "EvaluationError", Message: "no such key: sources"},
		}, Notes: []string{"also set in /etc/sysctl.d/a.conf with the value 0"}, Status: map[string]any{"live": "1"}},
		{Kind: "Sysctl", ID: "vm.swappiness", Conditions: []v1alpha1.ObjectCondition{}},
	}}
}

func TestGetObjectsTable(t *testing.T) {
	var req v1alpha1.ObjectsRequest
	fc := &fakeClient{t: t, objects: func(r v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		req = r
		return sampleObjects(), nil
	}}
	code, out, stderr := run(t, fc, "get", "objects", "web-07", "--kind", "Sysctl", "-g", "3", "--flagged")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if req.Name != "web-07" || req.Kind != "Sysctl" || !req.Flagged || req.Generation == nil || *req.Generation != 3 || req.IncludeStatus {
		t.Errorf("request = %+v", req)
	}
	for _, want := range []string{
		"KIND", "IDENTITY", "CONDITIONS", "NOTES",
		"net.ipv4.ip_forward", "LiveDiffersFromPersisted,SetElsewhere?",
		"also set in /etc/sysctl.d/a.conf with the value 0",
		"cannot judge SetElsewhere on Sysctl/net.ipv4.ip_forward: EvaluationError: no such key: sources",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// An object without a condition has a dash.
	if line := lineWith(out, "vm.swappiness"); !strings.Contains(line, "-") {
		t.Errorf("line of an unflagged object = %q", line)
	}
}

func lineWith(out, s string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	return ""
}

func TestGetObjectsJSON(t *testing.T) {
	var req v1alpha1.ObjectsRequest
	fc := &fakeClient{t: t, objects: func(r v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		req = r
		return sampleObjects(), nil
	}}
	code, out, stderr := run(t, fc, "get", "objects", "web-07", "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if !req.IncludeStatus || req.Generation != nil {
		t.Errorf("request = %+v, want the status and the latest generation", req)
	}
	var back v1alpha1.ObjectList
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if back.Generation != 3 || len(back.Items) != 2 || back.Items[0].Status["live"] != "1" ||
		back.Items[0].Conditions[0].Type != "LiveDiffersFromPersisted" {
		t.Errorf("output = %+v", back)
	}
}

func TestGetObjectsEmpty(t *testing.T) {
	fc := &fakeClient{t: t, objects: func(v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		return &v1alpha1.ObjectList{Target: "web-07", Generation: 0, Items: []v1alpha1.ObjectItem{}}, nil
	}}
	code, out, _ := run(t, fc, "get", "objects", "web-07", "--flagged")
	if code != ExitOK || !strings.Contains(out, "no object has a condition or a note in generation 0 of web-07") {
		t.Errorf("exit code %d, output %q", code, out)
	}
}

func TestGetObjectsUsage(t *testing.T) {
	for _, args := range [][]string{
		{"get", "objects"},
		{"get", "objects", "web-07", "-g", "-2"},
		{"get", "objects", "web-07", "-o", "xml"},
	} {
		code, _, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage {
			t.Errorf("%v: exit code %d, want %d; stderr: %s", args, code, ExitUsage, stderr)
		}
	}
}

func TestGetTargetShowsObjectConditions(t *testing.T) {
	tg := &v1alpha1.Target{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindTarget},
		Metadata: v1alpha1.ObjectMeta{Name: "web-07"},
		Status: &v1alpha1.TargetStatus{Conditions: []v1alpha1.Condition{}, ObjectConditions: []v1alpha1.ObjectConditionCount{
			{Kind: "Sysctl", Type: "LiveDiffersFromPersisted", Status: v1alpha1.ConditionTrue, Count: 2},
			{Kind: "SudoRule", Type: "PermitsAll", Status: v1alpha1.ConditionUnknown, Count: 1},
		}},
	}
	fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) { return tg, nil }}
	code, out, stderr := run(t, fc, "get", "target", "web-07")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	for _, want := range []string{"object conditions (lemano get objects web-07 --flagged):", "Sysctl LiveDiffersFromPersisted: 2", "SudoRule PermitsAll?: 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

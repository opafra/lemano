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

func TestStateListTable(t *testing.T) {
	var req v1alpha1.ObjectsRequest
	fc := &fakeClient{t: t, objects: func(r v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		req = r
		return sampleObjects(), nil
	}}
	code, out, stderr := run(t, fc, "state", "list", "web-07", "--kind", "Sysctl", "-g", "3", "--flagged")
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

func TestStateListJSON(t *testing.T) {
	var req v1alpha1.ObjectsRequest
	fc := &fakeClient{t: t, objects: func(r v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		req = r
		return sampleObjects(), nil
	}}
	code, out, stderr := run(t, fc, "state", "list", "web-07", "-o", "json")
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

func TestStateListEmpty(t *testing.T) {
	fc := &fakeClient{t: t, objects: func(v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		return &v1alpha1.ObjectList{Target: "web-07", Generation: 0, Items: []v1alpha1.ObjectItem{}}, nil
	}}
	code, out, _ := run(t, fc, "state", "list", "web-07", "--flagged")
	if code != ExitOK || !strings.Contains(out, "no object has a condition or a note in generation 0 of web-07") {
		t.Errorf("exit code %d, output %q", code, out)
	}
}

func TestStateListUsage(t *testing.T) {
	for _, args := range [][]string{
		{"state", "list"},
		{"state", "list", "web-07", "-g", "-2"},
		{"state", "list", "web-07", "-o", "xml"},
	} {
		code, _, stderr := run(t, &fakeClient{t: t}, args...)
		if code != ExitUsage {
			t.Errorf("%v: exit code %d, want %d; stderr: %s", args, code, ExitUsage, stderr)
		}
	}
}

func TestTargetShowObjectConditions(t *testing.T) {
	tg := &v1alpha1.Target{
		TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindTarget},
		Metadata: v1alpha1.ObjectMeta{Name: "web-07"},
		Status: &v1alpha1.TargetStatus{Conditions: []v1alpha1.Condition{}, ObjectConditions: []v1alpha1.ObjectConditionCount{
			{Kind: "Sysctl", Type: "LiveDiffersFromPersisted", Status: v1alpha1.ConditionTrue, Count: 2},
			{Kind: "SudoRule", Type: "PermitsAll", Status: v1alpha1.ConditionUnknown, Count: 1},
		}},
	}
	fc := &fakeClient{t: t, target: func(v1alpha1.GetTargetRequest) (*v1alpha1.Target, error) { return tg, nil }}
	code, out, stderr := run(t, fc, "target", "show", "web-07")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	for _, want := range []string{"object conditions (lemano state list web-07 --flagged):", "Sysctl LiveDiffersFromPersisted: 2", "SudoRule PermitsAll?: 1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// allObjectsClient serves two targets with objects, and a third that has
// no generation yet.
func allObjectsClient(t *testing.T, sel *string, reqs *[]v1alpha1.ObjectsRequest) *fakeClient {
	t.Helper()
	target := func(name string, gen *v1alpha1.GenerationRef) v1alpha1.Target {
		return v1alpha1.Target{
			TypeMeta: v1alpha1.TypeMeta{APIVersion: v1alpha1.APIVersion, Kind: v1alpha1.KindTarget},
			Metadata: v1alpha1.ObjectMeta{Name: name},
			Status:   &v1alpha1.TargetStatus{LatestGeneration: gen},
		}
	}
	return &fakeClient{t: t,
		targets: func(r v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
			*sel = r.Selector
			return &v1alpha1.TargetList{Items: []v1alpha1.Target{
				target("db-01", &v1alpha1.GenerationRef{Seq: 7}),
				target("fresh", nil),
				target("web-07", &v1alpha1.GenerationRef{Seq: 3}),
			}}, nil
		},
		objects: func(r v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
			*reqs = append(*reqs, r)
			if r.Name == "db-01" {
				return &v1alpha1.ObjectList{Target: "db-01", Generation: 7, Items: []v1alpha1.ObjectItem{
					{Kind: "Package", ID: "postgresql", Conditions: []v1alpha1.ObjectCondition{}},
				}}, nil
			}
			l := sampleObjects()
			l.Items = l.Items[:1]
			return l, nil
		},
	}
}

func TestStateListAllTargetsTable(t *testing.T) {
	var (
		sel  string
		reqs []v1alpha1.ObjectsRequest
	)
	code, out, stderr := run(t, allObjectsClient(t, &sel, &reqs), "state", "list", "-A", "-l", "env=prod", "--kind", "Package", "--flagged")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if sel != "env=prod" {
		t.Errorf("selector = %q, want env=prod", sel)
	}
	if len(reqs) != 2 || reqs[0].Name != "db-01" || reqs[1].Name != "web-07" ||
		reqs[0].Kind != "Package" || !reqs[0].Flagged || reqs[0].Generation != nil || reqs[1].IncludeStatus {
		t.Errorf("requests = %+v, want the latest generation of the two targets that have one, with the filters", reqs)
	}
	for _, want := range []string{"TARGET", "KIND", "IDENTITY", "db-01", "postgresql", "web-07", "net.ipv4.ip_forward",
		"cannot judge SetElsewhere on Sysctl/net.ipv4.ip_forward of web-07"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "fresh") {
		t.Errorf("a target with no generation is listed:\n%s", out)
	}
	if line := lineWith(out, "postgresql"); !strings.HasPrefix(line, "db-01") {
		t.Errorf("the row of postgresql starts with %q, want its target", line)
	}
}

func TestStateListAllTargetsJSON(t *testing.T) {
	var (
		sel  string
		reqs []v1alpha1.ObjectsRequest
	)
	code, out, stderr := run(t, allObjectsClient(t, &sel, &reqs), "state", "list", "-A", "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code %d; stderr: %s", code, stderr)
	}
	if !reqs[0].IncludeStatus {
		t.Errorf("request = %+v, want the status with -o json", reqs[0])
	}
	var back v1alpha1.AllObjectList
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if len(back.Items) != 2 || back.Items[0].Target != "db-01" || back.Items[1].Target != "web-07" ||
		back.Items[0].Generation == nil || *back.Items[0].Generation != 7 || *back.Items[1].Generation != 3 {
		t.Errorf("items = %+v, want one per target, each naming its target and generation", back.Items)
	}
}

func TestStateListAllTargetsEmpty(t *testing.T) {
	fc := &fakeClient{t: t, targets: func(v1alpha1.GetTargetsRequest) (*v1alpha1.TargetList, error) {
		return &v1alpha1.TargetList{}, nil
	}}
	if code, out, _ := run(t, fc, "state", "list", "-A"); code != ExitOK || !strings.Contains(out, "no objects in the latest generation of any target") {
		t.Errorf("exit code %d, output %q", code, out)
	}
	if _, out, _ := run(t, fc, "state", "list", "-A", "-o", "json"); !strings.Contains(out, `"items": []`) {
		t.Errorf("an empty list must print an empty array: %q", out)
	}
}

func TestStateListAllTargetsRefusals(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"state", "list"}, "-A"},
		{[]string{"state", "list", "web-07", "-A"}, "not both"},
		{[]string{"state", "list", "web-07", "-l", "env=prod"}, "-A"},
		{[]string{"state", "list", "-A", "--generation", "3"}, "--generation"},
		{[]string{"state", "list", "-A", "-g", "0"}, "--generation"},
	} {
		code, _, stderr := run(t, &fakeClient{t: t}, tc.args...)
		if code != ExitUsage || !strings.Contains(stderr, tc.want) {
			t.Errorf("%v: exit code %d, stderr %q; want a usage error naming %q", tc.args, code, stderr, tc.want)
		}
	}
	// The usage line of the missing name names both forms.
	_, _, stderr := run(t, &fakeClient{t: t}, "state", "list")
	if !strings.Contains(stderr, "lemano state list NAME") || !strings.Contains(stderr, "lemano state list -A") {
		t.Errorf("usage line = %q, want both forms", stderr)
	}
}

func summarisedObjects() *v1alpha1.ObjectList {
	l := sampleObjects()
	l.Summary = &v1alpha1.StateSummary{
		Kinds: []v1alpha1.KindSummary{
			{Kind: "Package", Listed: 0, Counted: 131, Rule: "installed with the system, or only as dependencies of others"},
			{Kind: "Sysctl", Listed: 2, Counted: 884, Rule: "no file sets them"},
			{Kind: "User", Listed: 3},
		},
		MissingFromBaseline: 2,
	}
	return l
}

// TestStateListReadable checks that the list is readable by default, that
// --all asks for every object, and that what is counted is said below the
// table with its rule.
func TestStateListReadable(t *testing.T) {
	var req v1alpha1.ObjectsRequest
	fc := &fakeClient{t: t, objects: func(r v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		req = r
		if r.Readable {
			return summarisedObjects(), nil
		}
		return sampleObjects(), nil
	}}
	code, out, stderr := run(t, fc, "state", "list", "web-07")
	if code != ExitOK || !req.Readable {
		t.Fatalf("exit code %d, request %+v; stderr: %s", code, req, stderr)
	}
	for _, want := range []string{
		"listed 5 of 1020 objects; 1015 counted, not listed (lemano state list web-07 --all lists every object):",
		"Package", "131", "installed with the system, or only as dependencies of others",
		"Sysctl", "884", "no file sets them",
		"2 objects of the baseline are missing",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "User ") {
		t.Errorf("a kind with nothing counted is named:\n%s", out)
	}
	code, out, stderr = run(t, fc, "state", "list", "web-07", "--all")
	if code != ExitOK || req.Readable || strings.Contains(out, "counted") {
		t.Errorf("--all: exit code %d, request %+v, output %q; stderr: %s", code, req, out, stderr)
	}
}

// TestStateListAllTargetsReadable checks that the counts of the targets are
// added up below the table of -A.
func TestStateListAllTargetsReadable(t *testing.T) {
	var sel string
	var reqs []v1alpha1.ObjectsRequest
	fc := allObjectsClient(t, &sel, &reqs)
	fc.objects = func(r v1alpha1.ObjectsRequest) (*v1alpha1.ObjectList, error) {
		reqs = append(reqs, r)
		l := sampleObjects()
		l.Target = r.Name
		l.Summary = &v1alpha1.StateSummary{Kinds: []v1alpha1.KindSummary{{Kind: "Sysctl", Listed: 2, Counted: 10, Rule: "no file sets them"}}}
		return l, nil
	}
	code, out, stderr := run(t, fc, "state", "list", "-A")
	if code != ExitOK || !reqs[0].Readable {
		t.Fatalf("exit code %d, request %+v; stderr: %s", code, reqs, stderr)
	}
	if want := "listed 4 of 24 objects; 20 counted, not listed (lemano state list -A --all lists every object):"; !strings.Contains(out, want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	if code, _, _ := run(t, fc, "state", "list", "-A", "--all"); code != ExitOK || reqs[len(reqs)-1].Readable {
		t.Errorf("--all with -A: exit code %d, request %+v", code, reqs[len(reqs)-1])
	}
}

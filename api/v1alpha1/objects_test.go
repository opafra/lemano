// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package v1alpha1

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// An object's conditions are part of its status in a document, in the
// shape of Kubernetes' conditions, and the item reads back as it was.
func TestObjectItemConditionsLiveInStatus(t *testing.T) {
	gen := int64(2)
	in := ObjectItem{
		Target: "web-07", Generation: &gen, Kind: "Package", ID: "nginx",
		Conditions: []ObjectCondition{{Type: "Held", Status: ConditionTrue}, {Type: "Odd", Status: ConditionUnknown, Reason: "EvaluationError", Message: "no such field"}},
		Notes:      []string{"held"},
		Status:     map[string]any{"version": "1.24"},
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	if _, top := raw["conditions"]; top {
		t.Errorf("conditions at the top of the item: %s", b)
	}
	status, _ := raw["status"].(map[string]any)
	want := []any{
		map[string]any{"type": "Held", "status": "True"},
		map[string]any{"type": "Odd", "status": "Unknown", "reason": "EvaluationError", "message": "no such field"},
	}
	if diff := cmp.Diff(want, status["conditions"]); diff != "" {
		t.Errorf("status.conditions (-want +got):\n%s", diff)
	}
	if status["version"] != "1.24" {
		t.Errorf("status = %v, want the object's own fields beside the conditions", status)
	}
	var back ObjectItem
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(in, back); diff != "" {
		t.Errorf("round trip (-want +got):\n%s", diff)
	}
	if in.Status["conditions"] != nil {
		t.Error("marshalling changed the item's own status")
	}
}

// An item without conditions still says so, and one without a status
// has an empty one.
func TestObjectItemWithoutConditions(t *testing.T) {
	b, err := json.Marshal(ObjectItem{Kind: "Sysctl", ID: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), `{"kind":"Sysctl","id":"a","status":{"conditions":[]}}`; got != want {
		t.Errorf("item = %s, want %s", got, want)
	}
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/opafra/lemano/api/v1alpha1"
)

func fieldDiff() *v1alpha1.Diff {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	return &v1alpha1.Diff{
		Target: "web-07", From: 0, To: 1, FromTargetUID: "uid", ToTargetUID: "uid",
		Facts: []v1alpha1.FactChange{},
		Objects: v1alpha1.ObjectDiff{
			Added: []string{}, Removed: []string{},
			Changed: []string{"Cron/root/0a1b2c3d4e5f", "File//etc/ssh/sshd_config"},
			Fields: map[string][]v1alpha1.FieldChange{
				"Cron/root/0a1b2c3d4e5f": {
					{Path: "/status/command", Op: "replace", Sensitive: true},
					{Path: "/status/env/MAILTO", Op: "add", To: raw(`"root"`)},
					{Path: "/status/schedule", Op: "replace", From: raw(`"0 * * * *"`), To: raw(`"5 * * * *"`)},
				},
				"File//etc/ssh/sshd_config": {
					{Path: "/status/mode", Op: "replace", From: raw(`"0644"`), To: raw(`"0600"`)},
					{Path: "/status/a.b/~1x", Op: "remove", From: raw(`3`)},
					{Path: "/status/rules/1/commands/0", Op: "add", Sensitive: true},
				},
			},
		},
	}
}

// TestDiffFields is acceptance item 1 of L1.2 on the CLI: each changed
// object lists its changed fields, dotted, and a sensitive field shows
// without a value.
func TestDiffFields(t *testing.T) {
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) { return fieldDiff(), nil }}
	code, stdout, _ := run(t, fc, "diff", "web-07", "0", "1")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	want := `  ~ Cron/root/0a1b2c3d4e5f
      ~ status.command: (sensitive value)
      + status.env.MAILTO: "root"
      ~ status.schedule: "0 * * * *" -> "5 * * * *"
  ~ File//etc/ssh/sshd_config
      ~ status.mode: "0644" -> "0600"
      - status."a.b"./x: 3
      + status.rules.1.commands.0: (sensitive value)
`
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks the fields:\n%s\nwant:\n%s", stdout, want)
	}

	code, stdout, _ = run(t, fc, "diff", "web-07", "0", "1", "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	var got struct {
		Objects struct {
			Fields map[string][]map[string]any `json:"fields"`
		} `json:"objects"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, stdout)
	}
	sensitive := got.Objects.Fields["Cron/root/0a1b2c3d4e5f"][0]
	if sensitive["path"] != "/status/command" || sensitive["op"] != "replace" || sensitive["sensitive"] != true {
		t.Errorf("json sensitive field = %v", sensitive)
	}
	if _, ok := sensitive["from"]; ok {
		t.Errorf("json sensitive field has from: %v", sensitive)
	}
	if _, ok := sensitive["to"]; ok {
		t.Errorf("json sensitive field has to: %v", sensitive)
	}
	if f := got.Objects.Fields["Cron/root/0a1b2c3d4e5f"][2]; f["from"] != "0 * * * *" || f["to"] != "5 * * * *" {
		t.Errorf("json schedule field = %v", f)
	}
}

// TestDiffKindUpdated: a kind that was read with another version is named
// once, with the count of its objects, and its objects are not listed as
// changed.
func TestDiffKindUpdated(t *testing.T) {
	d := &v1alpha1.Diff{
		Target: "web-07", From: 0, To: 1, FromTargetUID: "uid", ToTargetUID: "uid",
		Facts: []v1alpha1.FactChange{},
		Objects: v1alpha1.ObjectDiff{
			Added: []string{}, Removed: []string{}, Changed: []string{},
			KindUpdated: []v1alpha1.KindUpdate{{Kind: "Package", From: "1.0.0", To: "1.1.0", Objects: 181}},
		},
	}
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) { return d, nil }}
	_, stdout, _ := run(t, fc, "diff", "web-07", "0", "1")
	want := "\nKinds updated:\n  Package: kind updated 1.0.0 -> 1.1.0, 181 objects, no content change\n\nObjects: no change\n"
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks %q:\n%s", want, stdout)
	}
	_, stdout, _ = run(t, fc, "diff", "web-07", "0", "1", "-o", "json")
	if !strings.Contains(stdout, `"kindUpdated"`) || !strings.Contains(stdout, `"objects": 181`) && !strings.Contains(stdout, `"objects":181`) {
		t.Errorf("json lacks the kind update:\n%s", stdout)
	}
}

// TestDiffSensitiveFacts: a fact that Lemano keeps sealed shows as
// "(sensitive value)" in text, with the sign of what happened to it, and
// as "sensitive": true with no value in JSON.
func TestDiffSensitiveFacts(t *testing.T) {
	d := &v1alpha1.Diff{
		Target: "web-07", From: 0, To: 1, FromTargetUID: "uid", ToTargetUID: "uid",
		Facts: []v1alpha1.FactChange{
			{Name: "hostname", Old: json.RawMessage(`"a"`), New: json.RawMessage(`"b"`)},
			{Name: "ssh.effective.forcecommand", Sensitive: true, Op: v1alpha1.FieldReplace},
			{Name: "ssh.effective.setenv", Sensitive: true, Op: v1alpha1.FieldAdd},
		},
		Objects: v1alpha1.ObjectDiff{Added: []string{}, Removed: []string{}, Changed: []string{}},
	}
	fc := &fakeClient{t: t, diff: func(v1alpha1.DiffRequest) (*v1alpha1.Diff, error) { return d, nil }}
	_, stdout, _ := run(t, fc, "diff", "web-07", "0", "1")
	want := `  ~ hostname: "a" -> "b"
  ~ ssh.effective.forcecommand: (sensitive value)
  + ssh.effective.setenv: (sensitive value)
`
	if !strings.Contains(stdout, want) {
		t.Errorf("stdout lacks the facts:\n%s\nwant:\n%s", stdout, want)
	}
	_, stdout, _ = run(t, fc, "diff", "web-07", "0", "1", "-o", "json")
	var got struct {
		Facts []map[string]any `json:"facts"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, stdout)
	}
	f := got.Facts[1]
	if f["name"] != "ssh.effective.forcecommand" || f["sensitive"] != true || f["op"] != "replace" {
		t.Errorf("json sensitive fact = %v", f)
	}
	if _, ok := f["old"]; ok {
		t.Errorf("json sensitive fact has old: %v", f)
	}
	if _, ok := f["new"]; ok {
		t.Errorf("json sensitive fact has new: %v", f)
	}
}

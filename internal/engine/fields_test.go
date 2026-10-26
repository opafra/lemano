// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/kinds"
)

// record decodes a record as the engine reads it, numbers as written.
func testRecord(t *testing.T, doc string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSensitiveFact(t *testing.T) {
	seal := "hmac-sha256:" + strings.Repeat("ab", 32)
	tests := []struct {
		name   string
		values []string
		want   bool
	}{
		{"ssh.effective.forcecommand", []string{`["none"]`, `["none"]`}, true},
		{"ssh.effective.subsystem", nil, true},
		{"ssh.effective.port", []string{`["22"]`, `["2222"]`}, false},
		{"hostname", []string{`"web-07"`}, false},
		{"ssh.effective.custom", []string{`["` + seal + `"]`}, true},
		{"ssh.effective.other", []string{`["sftp ` + seal + `"]`}, true},
		{"ssh.effective.other", []string{`["hmac-sha256:short"]`}, false},
	}
	for _, tt := range tests {
		var raws []json.RawMessage
		for _, v := range tt.values {
			raws = append(raws, json.RawMessage(v))
		}
		if got := sensitiveFact(tt.name, raws...); got != tt.want {
			t.Errorf("sensitiveFact(%s, %v) = %v, want %v", tt.name, tt.values, got, tt.want)
		}
	}
}

func TestDiffRecords(t *testing.T) {
	const keyed = "hmac-sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	const keyed2 = "hmac-sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	cron := &kinds.Kind{Name: "Cron", Sensitive: []string{"command", "rules.*.commands.*"}}
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	for _, tc := range []struct {
		name string
		kind *kinds.Kind
		a, b string
		want []v1alpha1.FieldChange
	}{
		{
			name: "a value replaced, the identity ignored",
			kind: cron,
			a:    `{"kind":"Cron","id":"a","kindVersion":"1.0.0","status":{"port":"22","n":10}}`,
			b:    `{"kind":"Cron","id":"b","kindVersion":"1.0.0","status":{"port":"2222","n":10.0}}`,
			want: []v1alpha1.FieldChange{
				{Path: "/status/n", Op: "replace", From: raw(`10`), To: raw(`10.0`)},
				{Path: "/status/port", Op: "replace", From: raw(`"22"`), To: raw(`"2222"`)},
			},
		},
		{
			name: "nested fields added and removed one by one",
			kind: cron,
			a:    `{"kindVersion":"1.0.0","status":{"env":{"PATH":"/bin"}}}`,
			b:    `{"kindVersion":"1.1.0","status":{"env":{"MAILTO":"root","SHELL":"/bin/sh"},"extra":{}}}`,
			want: []v1alpha1.FieldChange{
				{Path: "/kindVersion", Op: "replace", From: raw(`"1.0.0"`), To: raw(`"1.1.0"`)},
				{Path: "/status/env/MAILTO", Op: "add", To: raw(`"root"`)},
				{Path: "/status/env/PATH", Op: "remove", From: raw(`"/bin"`)},
				{Path: "/status/env/SHELL", Op: "add", To: raw(`"/bin/sh"`)},
				{Path: "/status/extra", Op: "add", To: raw(`{}`)},
			},
		},
		{
			name: "array elements by index, in numeric order",
			kind: cron,
			a:    `{"status":{"l":["a","b","c","d","e","f","g","h","i","j"]}}`,
			b:    `{"status":{"l":["a","b","c","d","e","f","g","h","i","x","k",null]}}`,
			want: []v1alpha1.FieldChange{
				{Path: "/status/l/9", Op: "replace", From: raw(`"j"`), To: raw(`"x"`)},
				{Path: "/status/l/10", Op: "add", To: raw(`"k"`)},
				{Path: "/status/l/11", Op: "add", To: raw(`null`)},
			},
		},
		{
			name: "a value that becomes an object",
			kind: cron,
			a:    `{"status":{"v":"x"}}`,
			b:    `{"status":{"v":{"y":true}}}`,
			want: []v1alpha1.FieldChange{
				{Path: "/status/v", Op: "remove", From: raw(`"x"`)},
				{Path: "/status/v/y", Op: "add", To: raw(`true`)},
			},
		},
		{
			name: "sensitive fields carry no value, even inside an added element",
			kind: cron,
			a:    `{"status":{"command":"` + keyed + `","rules":[{"users":["a"],"commands":["` + keyed + `"]}]}}`,
			b:    `{"status":{"command":"` + keyed2 + `","rules":[{"users":["a"],"commands":["` + keyed + `"]},{"users":["b"],"commands":["` + keyed2 + `"]}]}}`,
			want: []v1alpha1.FieldChange{
				{Path: "/status/command", Op: "replace", Sensitive: true},
				{Path: "/status/rules/1/commands/0", Op: "add", Sensitive: true},
				{Path: "/status/rules/1/users/0", Op: "add", To: raw(`"b"`)},
			},
		},
		{
			name: "a kind no longer known: keyed hashes hidden",
			kind: nil,
			a:    `{"status":{"command":"` + keyed + `","file":"/a"}}`,
			b:    `{"status":{"command":"` + keyed2 + `","file":"/b"}}`,
			want: []v1alpha1.FieldChange{
				{Path: "/status/command", Op: "replace", Sensitive: true},
				{Path: "/status/file", Op: "replace", From: raw(`"/a"`), To: raw(`"/b"`)},
			},
		},
		{
			name: "pointer escapes",
			kind: cron,
			a:    `{"status":{"a/b":{"c~d":1}}}`,
			b:    `{"status":{"a/b":{"c~d":2}}}`,
			want: []v1alpha1.FieldChange{
				{Path: "/status/a~1b/c~0d", Op: "replace", From: raw(`1`), To: raw(`2`)},
			},
		},
		{
			name: "same record",
			kind: cron,
			a:    `{"status":{"command":"` + keyed + `","x":[1,{"y":null}]}}`,
			b:    `{"status":{"command":"` + keyed + `","x":[1,{"y":null}]}}`,
			want: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := diffRecords(tc.kind, testRecord(t, tc.a), testRecord(t, tc.b))
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("diffRecords (-want +got):\n%s", diff)
			}
			b, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte("hmac-sha256:")) {
				t.Errorf("a field change carries a keyed hash: %s", b)
			}
		})
	}
}

// TestDiffFieldsOfSensitiveObjects is acceptance item 1 of L1.2 on the
// engine: diff names the field that changed in each changed object, and
// a sensitive field shows as changed with no value at all, neither the
// text nor its keyed hash.
func TestDiffFieldsOfSensitiveObjects(t *testing.T) {
	h := newHarness(t)
	h.eng.kinds = sensitiveKinds(t)
	h.host("web-07", sensitiveStream(""), sensitiveStream("-changed"))
	tg := target("web-07", nil)
	h.discoverFull(t, tg)
	if r := h.discoverFull(t, tg); r.Generation == nil || *r.Generation != 1 {
		t.Fatalf("second pass = %+v, want generation 1", r)
	}
	d, err := h.eng.Diff(t.Context(), "web-07", 0, 1, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]v1alpha1.FieldChange{
		"SudoRule//etc/sudoers.d/backup": {{Path: "/status/rules/0/commands/1", Op: "replace", Sensitive: true}},
	}
	if diff := cmp.Diff(want, d.Objects.Fields); diff != "" {
		t.Errorf("diff fields (-want +got):\n%s", diff)
	}
	// The facts keep their own form (sshd's command settings as keyed
	// hashes); the objects carry no keyed hash.
	shown, err := json.Marshal(d.Objects)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{markerSudo, "hunter2", "hmac-sha256:"} {
		if strings.Contains(string(shown), m) {
			t.Errorf("the diff holds %q: %s", m, shown)
		}
	}
	// A diff of a generation with itself changes nothing.
	same, err := h.eng.Diff(t.Context(), "web-07", 1, 1, DiffOptions{})
	if err != nil || len(same.Objects.Changed) != 0 || same.Objects.Fields != nil {
		t.Errorf("diff 1 1 = %+v, %v; want no change", same, err)
	}
}

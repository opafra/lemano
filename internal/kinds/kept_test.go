// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

// Only the fields a kind keeps are given to keep, with the sealed value
// that stands in their place; the first failure comes back once every
// field is sealed.
func TestSealSensitiveKeeps(t *testing.T) {
	set, err := Load(sudoRuleFS(t, func(y string) string { return y }))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := set.Get("SudoRule")
	if want := []string{"rules.*.commands.*", "aliases.*.commands.*"}; !slices.Equal(k.Kept, want) {
		t.Fatalf("kept = %v, want %v", k.Kept, want)
	}
	status := map[string]any{
		"entries": int64(2),
		"rules": []any{
			map[string]any{"users": []any{"alice"}, "hosts": []any{"ALL"}, "nopasswd": true, "commands": []any{"/bin/a"}},
		},
		"aliases": []any{
			map[string]any{"type": "Cmnd_Alias", "name": "PUSH", "commands": []any{"/bin/push"}},
		},
	}
	kept := map[string]string{}
	if err := k.SealSensitive(status, testSeal, func(sealed string, text []byte) error {
		kept[sealed] = string(text)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(map[string]string{testSeal([]byte("/bin/a")): "/bin/a", testSeal([]byte("/bin/push")): "/bin/push"}, kept); diff != "" {
		t.Errorf("kept texts (-want +got):\n%s", diff)
	}
	boom := errors.New("boom")
	err = k.SealSensitive(map[string]any{"rules": []any{map[string]any{"commands": []any{"x", "y"}}}}, testSeal,
		func(string, []byte) error { return boom })
	if !errors.Is(err, boom) {
		t.Errorf("error = %v, want the keep function's", err)
	}
}

func TestKeptMustBeSensitive(t *testing.T) {
	m := sudoRuleFS(t, func(y string) string {
		return strings.Replace(y, "kept: [rules.*.commands.*, aliases.*.commands.*]", "kept: [defaults.*]", 1)
	})
	if _, err := Load(m); err == nil || !strings.Contains(err.Error(), "kept field defaults.* is not one of the sensitive fields") {
		t.Errorf("Load error = %v", err)
	}
}

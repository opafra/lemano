// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package kinds

import (
	"strings"
	"testing"
)

// FuzzDecodeStatus feeds field names and values a host could send to the
// Sysctl kind: decoding must never panic, and a status it returns must be
// one the validator can judge.
func FuzzDecodeStatus(f *testing.F) {
	f.Add("live", "1", "sources.0.file", "/etc/x")
	f.Add("sources.1.value", "a", "sources.0", "b")
	f.Add("a.b.c", "\xff", "a", "1")
	f.Add("", "", "...", "0")
	set, err := Builtin()
	if err != nil {
		f.Fatal(err)
	}
	k, _ := set.Get("Sysctl")
	f.Fuzz(func(t *testing.T, n1, v1, n2, v2 string) {
		st, err := k.DecodeStatus([]Field{{Name: n1, Value: []byte(v1)}, {Name: n2, Value: []byte(v2)}})
		if err != nil {
			return
		}
		// A value long enough not to be a field or keyword name must never
		// appear in the error.
		if err := k.ValidateStatus(st); err != nil && len(v1) > 8 && !strings.Contains(n1+n2, v1) && strings.Contains(err.Error(), v1) {
			t.Errorf("the validation error repeats a value: %v", err)
		}
	})
}

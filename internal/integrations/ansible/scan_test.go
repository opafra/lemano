// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"reflect"
	"strings"
	"testing"
)

func TestInterpreter(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"#!/usr/bin/python3.12\n", "/usr/bin/python3.12"},
		{"#!/opt/venv/bin/python -E\n", "/opt/venv/bin/python"},
	} {
		got, err := interpreter(strings.NewReader(c.line+"import x\n"), "ansible-playbook")
		if err != nil || got != c.want {
			t.Errorf("%q: %q, %v", c.line, got, err)
		}
	}
	if _, err := interpreter(strings.NewReader("ELF"), "x"); err == nil {
		t.Error("a binary gave an interpreter")
	}
}

func TestCallbacksFromDump(t *testing.T) {
	got := callbacksFromDump([]byte(`[{"name":"ANY_ERRORS_FATAL","value":false},{"name":"CALLBACKS_ENABLED","value":["profile_tasks","ara_default"]}]`))
	if !reflect.DeepEqual(got, []string{"profile_tasks", "ara_default"}) {
		t.Errorf("got %v", got)
	}
	if callbacksFromDump([]byte("not json")) != nil {
		t.Error("garbage gave callbacks")
	}
}

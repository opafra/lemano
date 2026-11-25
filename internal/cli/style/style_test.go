// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package style

import "testing"

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestEnabled(t *testing.T) {
	for _, tc := range []struct {
		name string
		e    Environment
		want bool
	}{
		{"a terminal", Environment{Terminal: true}, true},
		{"not a terminal", Environment{}, false},
		{"--no-color", Environment{Terminal: true, NoColorFlag: true}, false},
		{"--no-color beats FORCE_COLOR", Environment{NoColorFlag: true, Getenv: env(map[string]string{"FORCE_COLOR": "1"})}, false},
		{"NO_COLOR", Environment{Terminal: true, Getenv: env(map[string]string{"NO_COLOR": "1"})}, false},
		{"NO_COLOR empty is not set", Environment{Terminal: true, Getenv: env(map[string]string{"NO_COLOR": ""})}, true},
		{"FORCE_COLOR beats NO_COLOR", Environment{Getenv: env(map[string]string{"NO_COLOR": "1", "FORCE_COLOR": "1"})}, true},
		{"TERM=dumb", Environment{Terminal: true, Getenv: env(map[string]string{"TERM": "dumb"})}, false},
		{"FORCE_COLOR on a pipe", Environment{Getenv: env(map[string]string{"FORCE_COLOR": "1"})}, true},
		{"FORCE_COLOR with TERM=dumb", Environment{Getenv: env(map[string]string{"FORCE_COLOR": "1", "TERM": "dumb"})}, true},
		{"FORCE_COLOR=0", Environment{Getenv: env(map[string]string{"FORCE_COLOR": "0"})}, false},
		{"FORCE_COLOR=false", Environment{Getenv: env(map[string]string{"FORCE_COLOR": "false"})}, false},
	} {
		if got := Enabled(tc.e); got != tc.want {
			t.Errorf("%s: Enabled = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestStyles(t *testing.T) {
	on, off := New(true), Plain
	if got := on.Green("a"); got != "\x1b[32ma\x1b[0m" {
		t.Errorf("green = %q", got)
	}
	if got := on.Yellow(""); got != "" {
		t.Errorf("an empty text is coloured: %q", got)
	}
	for _, f := range []func(string) string{off.Bold, off.Dim, off.Red, off.Green, off.Yellow} {
		if got := f("text"); got != "text" {
			t.Errorf("a plain style changed the text: %q", got)
		}
	}
	if on.Marker("+", "x") != on.Green("x") || on.Marker("~", "x") != on.Yellow("x") || on.Marker("-", "x") != on.Red("x") || on.Marker("?", "x") != "x" {
		t.Error("a marker has the wrong colour")
	}
}

func TestWidthIgnoresTheCodes(t *testing.T) {
	on := New(true)
	for _, text := range []string{"changed", on.Yellow("changed"), on.Bold(on.Red("changed")), "éx"} {
		want := len([]rune(Strip(text)))
		if got := Width(text); got != want {
			t.Errorf("Width(%q) = %d, want %d", text, got, want)
		}
	}
	if Width(on.Red("changed")) != 7 {
		t.Error("the codes are counted in a width")
	}
	if got := Strip("a\x1b[1;31mb\x1b[0m\x1b[c"); got != "ab\x1b[c" {
		t.Errorf("Strip = %q, want only SGR sequences removed", got)
	}
}

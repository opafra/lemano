// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"strings"
	"testing"
)

// TestUsageErrors checks the exit code a mistake on the command line gets:
// 2, and a pointer to the help on standard error, before anything touches a
// store or a host.
func TestUsageErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		args []string
	}{
		{"unknown command", []string{"frobnicate"}},
		{"unknown flag", []string{"version", "--frobnicate"}},
		{"bad log level", []string{"--log-level", "loud", "version"}},
		{"bad output format", []string{"target", "list", "-o", "toml"}},
		{"missing argument", []string{"verify"}},
		{"names and selector together", []string{"discover", "a", "-l", "env=prod"}},
		{"no parallelism", []string{"discover", "--parallel", "0"}},
		{"unlock without force", []string{"unlock", "web-07"}},
		{"target without subcommand", []string{"target"}},
		{"diff with a bad generation", []string{"diff", "web-07", "first", "1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newEnv(t).expect(2, tt.args...)
			if r.Stdout != "" {
				t.Errorf("a usage error wrote to standard output:\n%s", r.Stdout)
			}
			if !strings.Contains(r.Stderr, "lemano --help") {
				t.Errorf("a usage error should point to the help; stderr:\n%s", r.Stderr)
			}
		})
	}
}

// TestVersion runs the one command that needs no store.
func TestVersion(t *testing.T) {
	t.Parallel()
	r := newEnv(t).expect(0, "version", "-o", "json")
	out := decode[struct {
		Engine string `json:"engine"`
		Wire   int    `json:"wire"`
		Go     string `json:"go"`
	}](t, r)
	if out.Engine == "" || out.Wire < 1 || !strings.HasPrefix(out.Go, "go") {
		t.Errorf("version = %+v, want an engine version, a wire version and a Go version", out)
	}
}

// TestNoStore checks that a command that needs a store says how to make one,
// and exits 1: an error with no class of its own.
func TestNoStore(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"target", "list"},
		{"history", "web-07"},
		{"verify", "web-07"},
	} {
		t.Run(args[0], func(t *testing.T) {
			t.Parallel()
			r := newEnv(t).expect(1, args...)
			if !strings.Contains(r.Stderr, "lemano init") {
				t.Errorf("stderr should say how to create the store:\n%s", r.Stderr)
			}
		})
	}
}

// TestUnknownTarget checks the exit code for a target that was never
// discovered.
func TestUnknownTarget(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.initStore()
	for _, args := range [][]string{
		{"target", "show", "nowhere"},
		{"history", "nowhere"},
		{"verify", "nowhere"},
		{"diff", "nowhere", "0", "1"},
	} {
		e.expect(1, args...)
	}
}

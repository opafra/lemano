// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import (
	"os"
	"testing"
)

// The helpers below run the commands that most tests need and decode what
// they print.

// initStore runs "lemano init" and expects it to succeed.
func (e *env) initStore() {
	e.t.Helper()
	e.expect(0, "init")
}

// discover runs "lemano discover" with -o json for the named targets in the
// test's targets folder and expects the exit code code. extra holds more
// arguments, such as --accept-new-host-key. It returns the results, and the
// single result when one target was named.
func (e *env) discover(code int, name string, extra ...string) discoverResult {
	e.t.Helper()
	args := append([]string{"discover", name, "-f", e.targetsDir, "-o", "json"}, extra...)
	out := decode[discoverOutput](e.t, e.expect(code, args...))
	if len(out.Results) != 1 || out.Results[0].Target != name {
		e.t.Fatalf("discover %s: results = %+v, want exactly one, for %s", name, out.Results, name)
	}
	return out.Results[0]
}

// target runs "lemano target show NAME -o json".
func (e *env) target(name string) targetObject {
	e.t.Helper()
	return decode[targetObject](e.t, e.expect(0, "target", "show", name, "-o", "json"))
}

// history runs "lemano history NAME -o json", with the passes when asked.
func (e *env) history(name string, passes bool) historyOutput {
	e.t.Helper()
	args := []string{"history", name, "-o", "json"}
	if passes {
		args = append(args, "--passes")
	}
	return decode[historyOutput](e.t, e.expect(0, args...))
}

// diff runs "lemano diff NAME FROM TO -o json".
func (e *env) diff(name, from, to string) diffOutput {
	e.t.Helper()
	return decode[diffOutput](e.t, e.expect(0, "diff", name, from, to, "-o", "json"))
}

// readFile returns the contents of a file the binary wrote.
func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // a file in the test's own temporary folder
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build e2e

package e2e

import "testing"

// slowScenario skips the calling test under -short, the flag Go provides
// for leaving out long-running tests. The scenarios that change a host
// through several passes are the slow ones: "make test-e2e" runs with
// -short and leaves them out, "make test-e2e-full" runs everything, and so
// does CI.
func slowScenario(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("a slow hand-change scenario: skipped under -short, run by test-e2e-full")
	}
}

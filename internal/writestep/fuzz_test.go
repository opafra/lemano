// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package writestep

import (
	"strings"
	"testing"
)

// FuzzParseResult checks that no output of a host makes the parser panic or
// accept a stream it cannot account for.
func FuzzParseResult(f *testing.F) {
	f.Add("H\twrite\t1\t0.1.0\nA\tW\tL2V0Yy94\tapplied\t" + strings.Repeat("a", 64) + "\t-\nZ\t1\n")
	f.Add("H\twrite\t1\t0.1.0\nE\tbWVzc2FnZQ==\nZ\t0\n")
	f.Add("")
	f.Fuzz(func(t *testing.T, in string) {
		res, err := ParseResult(strings.NewReader(in))
		if err != nil {
			return
		}
		for _, a := range res.Answers {
			if a.Status != Applied && a.Status != Skipped && a.Status != Failed {
				t.Fatalf("status %q", a.Status)
			}
		}
	})
}

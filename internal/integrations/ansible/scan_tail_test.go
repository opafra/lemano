// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"strings"
	"testing"
)

// The scan keeps the end of the program's error output, where the error
// is, not its start.
func TestTailWriterKeepsTheEnd(t *testing.T) {
	w := &tailWriter{n: 10}
	for _, s := range []string{"0123456", "789abc", "defg"} {
		if n, err := w.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if got := w.String(); got != "789abcdefg" {
		t.Errorf("kept %q, want the last 10 bytes", got)
	}
	long := &tailWriter{n: scanErrorBytes}
	_, _ = long.Write([]byte(strings.Repeat("x", 10000) + "\nthe error\n"))
	if got := long.String(); !strings.HasSuffix(got, "\nthe error\n") || len(got) != scanErrorBytes {
		t.Errorf("kept %d bytes ending %q", len(got), got[len(got)-12:])
	}
}

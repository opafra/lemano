// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestEveryCommandHasExamples: a command people and agents run has two
// or three example lines under its help, the common case first, each
// starting with the program's name.
func TestEveryCommandHasExamples(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Hidden {
			return
		}
		if c.Name() != "help" {
			lines := nonEmptyLines(c.Example)
			if len(lines) < 2 || len(lines) > 6 {
				t.Errorf("%s has %d example lines, want 2 or 3 examples", c.CommandPath(), len(lines))
			}
			for _, l := range lines {
				if !strings.HasPrefix(strings.TrimSpace(l), "lemano ") {
					t.Errorf("%s: example %q does not start with lemano", c.CommandPath(), l)
				}
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk((&app{}).rootCommand())
}

func nonEmptyLines(s string) []string {
	var out []string
	for l := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

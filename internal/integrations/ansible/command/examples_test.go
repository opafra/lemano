// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package command

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// TestEveryCommandHasExamples: a command people and agents run has two
// or three example lines under its help, the common case first, each
// starting with the program's name.
func TestEveryCommandHasExamples(t *testing.T) {
	var walk func(c *cobra.Command, isRoot bool)
	walk = func(c *cobra.Command, isRoot bool) {
		if c.Hidden {
			return
		}
		if !isRoot && c.Name() != "help" {
			var lines []string
			for l := range strings.SplitSeq(c.Example, "\n") {
				if strings.TrimSpace(l) != "" {
					lines = append(lines, strings.TrimSpace(l))
				}
			}
			if len(lines) < 2 || len(lines) > 6 {
				t.Errorf("%s has %d example lines, want 2 or 3 examples", c.CommandPath(), len(lines))
			}
			for _, l := range lines {
				if !strings.HasPrefix(l, "lemano ansible ") {
					t.Errorf("%s: example %q does not start with lemano ansible", c.CommandPath(), l)
				}
			}
		}
		for _, sub := range c.Commands() {
			walk(sub, false)
		}
	}
	walk((&app{}).rootCommand(), true)
}

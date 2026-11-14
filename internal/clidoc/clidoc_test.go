// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package clidoc

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func sampleTree() *cobra.Command {
	root := &cobra.Command{Use: "tool", Short: "A tool"}
	root.PersistentFlags().String("store", "", "path of the store")
	run := &cobra.Command{
		Use: "run NAME", Short: "Run a thing", Long: "Run a thing.\n\nIt has ``` fences in its text.",
		Example: "  tool run a\n  tool run b --force",
	}
	run.Flags().BoolP("force", "f", false, "do it | now")
	run.Flags().String("mode", "fast", "the mode")
	run.Flags().String("secret-flag", "", "hidden")
	_ = run.Flags().MarkHidden("secret-flag")
	hidden := &cobra.Command{Use: "internal", Short: "Not for people", Hidden: true}
	hidden.AddCommand(&cobra.Command{Use: "deep", Short: "Under a hidden command"})
	sub := &cobra.Command{Use: "sub", Short: "A group"}
	sub.AddCommand(&cobra.Command{Use: "leaf", Short: "A leaf", Example: "  tool sub leaf\n  tool sub leaf -x"})
	root.AddCommand(run, hidden, sub)
	return root
}

func TestPages(t *testing.T) {
	pages := Pages(sampleTree())
	for _, name := range []string{"tool.md", "tool_run.md", "tool_sub.md", "tool_sub_leaf.md", IndexPage} {
		if _, ok := pages[name]; !ok {
			t.Errorf("no page %s; have %v", name, keys(pages))
		}
	}
	for name := range pages {
		if strings.Contains(name, "internal") || strings.Contains(name, "deep") {
			t.Errorf("page %s for a hidden command", name)
		}
	}
	run := string(pages["tool_run.md"])
	for _, want := range []string{
		"# tool run\n", "Run a thing\n", "````text\nRun a thing.", "```\ntool run NAME\n```",
		"```sh\ntool run a\ntool run b --force\n```",
		"| `-f`, `--force` |  |  | do it \\| now |",
		"| `--mode` | string | `fast` | the mode |",
		"| `--store` | string |  | path of the store |",
		"[exit codes](../lemano/exit-codes.md)", "[tool](tool.md): the parent command",
	} {
		if !strings.Contains(run, want) {
			t.Errorf("tool_run.md lacks %q:\n%s", want, run)
		}
	}
	if strings.Contains(run, "secret-flag") {
		t.Error("a hidden flag is on the page")
	}
	if got := string(pages["tool_sub_leaf.md"]); !strings.Contains(got, "```\ntool sub leaf\n```") {
		t.Errorf("synopsis of a nested command:\n%s", got)
	}
	idx := string(pages[IndexPage])
	if !strings.Contains(idx, "| [tool run](tool_run.md) | Run a thing |") || strings.Contains(idx, "internal") {
		t.Errorf("index:\n%s", idx)
	}
	for name, b := range pages {
		if !strings.HasSuffix(string(b), "\n") || strings.HasSuffix(string(b), "\n\n") {
			t.Errorf("%s does not end in exactly one newline", name)
		}
	}
}

func TestPagesAreStable(t *testing.T) {
	a, b := Pages(sampleTree()), Pages(sampleTree())
	for name := range a {
		if string(a[name]) != string(b[name]) {
			t.Errorf("%s differs between two runs", name)
		}
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

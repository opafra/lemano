// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command gendocs writes the reference page of every command of lemano
// and lemano ansible under docs/reference/cli, from the commands' own
// help. Run it with "make docs".
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/internal/cli"
	"github.com/opafra/lemano/internal/clidoc"
	"github.com/opafra/lemano/internal/integrations/ansible/command"
)

// pages are the reference pages of both programs, by file name.
func pages() map[string][]byte {
	core := cli.Command("dev")
	var roots []*cobra.Command
	roots = append(roots, core)
	// lemano ansible is the command of the program lemano-ansible: its
	// pages hang under the core's root.
	for _, c := range command.Command("dev").Commands() {
		roots = append(roots, c)
	}
	return clidoc.Pages(roots...)
}

func main() {
	out := flag.String("out", "docs/reference/cli", "the folder of the pages")
	check := flag.Bool("check", false, "fail when the pages in the folder differ from the generated ones, writing nothing")
	flag.Parse()
	var err error
	if *check {
		err = verify(*out, pages())
	} else {
		err = write(*out, pages())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gendocs:", err)
		os.Exit(1)
	}
}

// write writes the pages and removes the Markdown files that are no
// longer pages.
func write(dir string, want map[string][]byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // documentation, meant to be read by everyone
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, ok := want[e.Name()]; !ok && strings.HasSuffix(e.Name(), ".md") {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	for name, b := range want {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil { //nolint:gosec // documentation, meant to be read by everyone
			return err
		}
	}
	return nil
}

// verify reports the pages that are missing, stale or extra.
func verify(dir string, want map[string][]byte) error {
	var problems []string
	for name, b := range want {
		got, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // the folder the operator names
		switch {
		case errors.Is(err, os.ErrNotExist):
			problems = append(problems, name+": missing")
		case err != nil:
			return err
		case !bytes.Equal(got, b):
			problems = append(problems, name+": differs from the generated page")
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, ok := want[e.Name()]; !ok && strings.HasSuffix(e.Name(), ".md") {
			problems = append(problems, e.Name()+": not a page of any command")
		}
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return fmt.Errorf("the pages in %s are out of date; run make docs:\n  %s", dir, strings.Join(problems, "\n  "))
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command selection prints the end-to-end tests that the changes in a
// checkout reach, as a regular expression for "go test -run" and the
// reasons for each choice.
//
// The changes are the files that differ from the merge base with the base
// branch (committed, staged and unstaged) and the new files git does not
// ignore. Each test lists in table.go the code it exercises; a changed
// file selects the tests that claim it. A changed file that no test claims
// selects the whole suite, and so does a change that every test depends
// on. Changes that no end-to-end test depends on (documentation, the
// website, unit tests) select nothing. The smoke tests are added to every
// selection that is not empty.
//
// The whole suite is also split into shards, each run by a job of its own
// on a lab that starts only the hosts its tests use (see shards.go).
//
// Usage:
//
//	go run ./test/e2e/selection [-base main] [-o text|json|run] [-changed-from FILE]
//	go run ./test/e2e/selection -shards [-o json] [-changed]
//	go run ./test/e2e/selection -shard NAME -o hosts|run [-changed]
//	go run ./test/e2e/selection -report LOG
//
// With -changed, the shards and their tests are those that the changes
// (see above) reach: a shard none of whose tests is reached is not named.
//
// With -changed-from (a file, or - for standard input) the changed files
// are read from a list, one path per line, instead of being asked of git.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, "selection:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer, stdin io.Reader) error {
	fs := flag.NewFlagSet("selection", flag.ContinueOnError)
	base := fs.String("base", "main", "the branch to compare with")
	format := fs.String("o", "text", "output: text, json, or run (only the -run pattern)")
	from := fs.String("changed-from", "", "read the changed files from this file (- for standard input) instead of asking git")
	shard := fs.String("shard", "", "print the hosts (-o hosts) or the -run pattern (-o run) of this shard of the whole suite")
	list := fs.Bool("shards", false, "print the names of the shards, one per line, or as a JSON array with -o json")
	only := fs.Bool("changed", false, "with -shard or -shards: only what the changes since -base reach (see -changed-from)")
	report := fs.String("report", "", "read the output of a go test -v run of the whole suite from this file and print the work of each shard")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *format != "text" && *format != "json" && *format != "run" && *format != "hosts" {
		return fmt.Errorf("unknown output %q", *format)
	}
	if *report != "" {
		return writeShardReport(stdout, *report)
	}

	// The shards and their tests are known without looking at the changes,
	// and so without git, unless -changed asks for those the changes reach.
	if (*list || *shard != "") && !*only {
		if *list {
			return writeShardNames(stdout, *format, nil)
		}
		return writeShard(stdout, *shard, *format, nil)
	}

	root, err := repoRoot()
	if err != nil {
		return err
	}
	var changed []string
	if *from != "" {
		changed, err = readList(*from, stdin)
	} else {
		changed, err = gitChanges(root, *base)
	}
	if err != nil {
		return err
	}

	sel, err := Select(root, changed, Table)
	if err != nil {
		return err
	}
	if *only {
		restrict := sel.Tests
		if restrict == nil {
			restrict = []string{}
		}
		if *list {
			return writeShardNames(stdout, *format, restrict)
		}
		if *shard != "" {
			return writeShard(stdout, *shard, *format, restrict)
		}
	}
	switch *format {
	case "run":
		_, err = fmt.Fprintln(stdout, sel.RunPattern())
	case "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(struct {
			Selection
			Run     string   `json:"run"`
			Changed []string `json:"changed"`
		}{sel, sel.RunPattern(), changed})
	default:
		err = writeText(stdout, sel, changed)
	}
	return err
}

func writeText(w io.Writer, sel Selection, changed []string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%d changed files\n", len(changed))
	for _, f := range sel.Ignored {
		fmt.Fprintf(&b, "  ignored: %s (no end-to-end test depends on it)\n", f)
	}
	switch {
	case sel.Full:
		b.WriteString("the whole suite runs:\n")
		for _, why := range sel.FullBecause {
			fmt.Fprintf(&b, "  %s\n", why)
		}
	case len(sel.Tests) == 0:
		b.WriteString("no end-to-end test is reached\n")
	default:
		fmt.Fprintf(&b, "%d tests:\n", len(sel.Tests))
		for _, r := range sel.Reasons {
			fmt.Fprintf(&b, "  %s: %s\n", r.Test, r.Why)
		}
	}
	if p := sel.RunPattern(); p != "" {
		fmt.Fprintf(&b, "run: %s\n", p)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func repoRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		wd, werr := os.Getwd()
		if werr != nil {
			return "", werr
		}
		// Without git, the working directory must be the root.
		if _, serr := os.Stat(filepath.Join(wd, "go.mod")); serr == nil {
			return wd, nil
		}
		return "", fmt.Errorf("find the repository root: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func readList(name string, stdin io.Reader) ([]string, error) {
	r := stdin
	if name != "-" {
		f, err := os.Open(name) //nolint:gosec // the list the person running the command names
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	var out []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			out = append(out, line)
		}
	}
	return out, sc.Err()
}

// gitChanges lists the files that differ from the merge base with base:
// committed since, staged, unstaged, and new files git does not ignore.
// Renames count as a deletion and an addition, so both paths are listed.
func gitChanges(root, base string) ([]string, error) {
	mb, err := git(root, "merge-base", base, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("find the merge base with %q: %w", base, err)
	}
	mergeBase := strings.TrimSpace(string(mb))
	changed, err := git(root, "diff", "--name-only", "--no-renames", "-z", mergeBase)
	if err != nil {
		return nil, err
	}
	untracked, err := git(root, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	for _, f := range append(bytes.Split(changed, []byte{0}), bytes.Split(untracked, []byte{0})...) {
		if s := string(f); s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

func git(root string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...) //nolint:gosec // fixed git subcommands
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.New(strings.TrimSpace(stderr.String() + " " + err.Error()))
	}
	return out, nil
}

// writeShardNames prints the shards' names, for a job matrix.
// With restrict set, only the shards that have a test among those are named.
func writeShardNames(w io.Writer, format string, restrict []string) error {
	names := make([]string, 0, len(Shards))
	for _, s := range Shards {
		if restrict == nil || len(s.Restrict(restrict)) > 0 {
			names = append(names, s.Name)
		}
	}
	if format == "json" {
		return json.NewEncoder(w).Encode(names)
	}
	_, err := fmt.Fprintln(w, strings.Join(names, "\n"))
	return err
}

// writeShard prints what one shard runs: the lab hosts it starts, the
// pattern of its tests, or both.
// With restrict set, the pattern and the list are those of the tests among
// restrict, and the pattern is empty when the shard has none.
func writeShard(w io.Writer, name, format string, restrict []string) error {
	s, err := ShardByName(name)
	if err != nil {
		return err
	}
	tests := s.RunTests()
	pattern := s.RunPattern()
	if restrict != nil {
		tests = s.Restrict(restrict)
		pattern = patternOf(tests)
	}
	switch format {
	case "hosts":
		_, err = fmt.Fprintln(w, strings.Join(s.Hosts, " "))
	case "run":
		_, err = fmt.Fprintln(w, pattern)
	case "json":
		err = json.NewEncoder(w).Encode(struct {
			Name  string   `json:"name"`
			Hosts []string `json:"hosts"`
			Tests []string `json:"tests"`
		}{s.Name, s.Hosts, tests})
	default:
		_, err = fmt.Fprintf(w, "%s: %d tests on %s\n", s.Name, len(s.RunTests()), strings.Join(s.Hosts, " "))
	}
	return err
}

func writeShardReport(w io.Writer, file string) error {
	f, err := os.Open(file) //nolint:gosec // the log the person running the command names
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	timings, err := ReadTimings(f)
	if err != nil {
		return err
	}
	return WriteReport(w, timings)
}

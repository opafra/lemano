// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Timing is what one run recorded for a top-level test.
type Timing struct {
	// Total is the time the test took, as go test prints it.
	Total time.Duration
	// Wait is the longest wait for a host's lease that the test logged. A
	// test that queues for a host takes that long without doing anything,
	// so Total less Wait is the time it worked.
	Wait time.Duration
}

// Work is the time the test spent working.
func (t Timing) Work() time.Duration {
	return max(t.Total-t.Wait, 0)
}

var (
	resultLine = regexp.MustCompile(`^--- (?:PASS|FAIL|SKIP): (Test[A-Za-z0-9_]+) \(([0-9.]+)s\)`)
	waitLine   = regexp.MustCompile(`^\s+\S+_test\.go:\d+: lease: waited (\S+) for `)
)

// ReadTimings reads the output of "go test -v" and returns the timing of
// each top-level test. The log lines of a test (and of its subtests) that
// follow its result line belong to it.
func ReadTimings(r io.Reader) (map[string]Timing, error) {
	out := map[string]Timing{}
	var current string
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if m := resultLine.FindStringSubmatch(line); m != nil {
			secs, err := strconv.ParseFloat(m[2], 64)
			if err != nil {
				return nil, err
			}
			current = m[1]
			out[current] = Timing{Total: time.Duration(secs * float64(time.Second))}
			continue
		}
		if current == "" || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "===") {
			continue
		}
		if m := waitLine.FindStringSubmatch(line); m != nil {
			if d, err := time.ParseDuration(m[1]); err == nil {
				t := out[current]
				t.Wait = max(t.Wait, d)
				out[current] = t
			}
		}
	}
	return out, sc.Err()
}

// WriteReport prints, for each shard, the work its tests did in a recorded
// run (the tests that go over every host count half in each of the two
// iterating shards), so that a shard that has grown can be seen and its
// tests moved. Tests the run did not record are listed.
func WriteReport(w io.Writer, timings map[string]Timing) error {
	var b strings.Builder
	iterating := 0
	for _, s := range Shards {
		if s.Iterating {
			iterating++
		}
	}
	for _, s := range Shards {
		var work, total time.Duration
		var missing []string
		for _, name := range s.RunTests() {
			t, ok := timings[name]
			if !ok {
				missing = append(missing, name)
				continue
			}
			share := 1.0
			if s.Iterating && contains(EveryHost, name) {
				share = 1 / float64(iterating)
			}
			work += time.Duration(float64(t.Work()) * share)
			total += time.Duration(float64(t.Total) * share)
		}
		fmt.Fprintf(&b, "%-18s %3d tests  work %6.1f min  elapsed %6.1f min", s.Name, len(s.RunTests()), work.Minutes(), total.Minutes())
		if len(missing) > 0 {
			fmt.Fprintf(&b, "  (not in the log: %s)", strings.Join(missing, " "))
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

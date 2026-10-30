// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/opafra/lemano/internal/linediff"
)

// CodifyText is the preview of a plan: per finding what changed, who
// changed it, the content diff and where the edit goes.
func CodifyText(plan *CodifyPlan, hosts []CodifyHost, playbooks []string) string {
	var b strings.Builder
	for _, h := range hosts {
		fmt.Fprintf(&b, "lemano ansible: %s checked against %s: %d drifted, %d missing, %d forgotten\n",
			h.Host, strings.Join(playbooks, ", "), h.Check.Counts.Drifted, h.Check.Counts.Missing, h.Check.Counts.Forgotten)
	}
	if len(plan.Findings) == 0 {
		b.WriteString("\neverything is in sync: nothing to codify\n")
		return b.String()
	}
	b.WriteString("\n")
	notPatched, left := 0, 0
	for _, f := range plan.Findings {
		if f.Left {
			// Named once, at the end: a narrowed run lists what it keeps.
			left++
			continue
		}
		b.WriteString(findingHead(f))
		if f.Attribution != "" {
			fmt.Fprintf(&b, "   %s\n", f.Attribution)
		}
		for _, ch := range f.Changes {
			fmt.Fprintf(&b, "   ~ %s\n", ch)
		}
		if f.NotShown != "" {
			fmt.Fprintf(&b, "   %s\n", f.NotShown)
		}
		for _, l := range strings.Split(strings.TrimSuffix(f.Diff, "\n"), "\n") {
			if l != "" {
				fmt.Fprintf(&b, "   %s\n", l)
			}
		}
		for _, e := range f.Edits {
			fmt.Fprintf(&b, "   edit: %s\n", e)
		}
		for _, n := range f.Notes {
			fmt.Fprintf(&b, "   note: %s\n", n)
		}
		if f.NotPatched != "" {
			notPatched++
			fmt.Fprintf(&b, "   not patched: %s\n", f.NotPatched)
		}
	}
	fmt.Fprintf(&b, "\nnot patched: %d\n", notPatched)
	if left > 0 {
		fmt.Fprintf(&b, "left out by --only or --skip: %d\n", left)
	}
	return b.String()
}

func findingHead(f Finding) string {
	s := fmt.Sprintf("%d. %-9s %s", f.N, stateWords[f.State], f.ID)
	if f.Role != "" {
		s += " (role " + f.Role + ")"
	}
	if len(f.Hosts) > 0 {
		s += " on " + strings.Join(f.Hosts, ", ")
	}
	return s + "\n"
}

// Patch writes a plan as a unified diff, with paths relative to the
// project root under a/ and b/, as git apply and patch -p1 read it. The
// findings come first, as plain text: both tools skip the text before
// the first file header.
func Patch(plan *CodifyPlan) string {
	var b strings.Builder
	b.WriteString("Proposed by lemano ansible codify: edits that make the roles describe the servers.\n\n")
	for _, f := range plan.Findings {
		if f.Left || len(f.Edits) == 0 {
			continue
		}
		line := strings.TrimSuffix(findingHead(f), "\n")
		if f.Attribution != "" {
			line += ": " + f.Attribution
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("\n")
	for _, p := range plan.Edited() {
		fe := plan.Files[p]
		from := "a/" + p
		if fe.Old == nil {
			from = "/dev/null"
		}
		fmt.Fprintf(&b, "--- %s\n+++ b/%s\n", from, p)
		b.WriteString(fileDiff(fe.Old, fe.New))
	}
	return b.String()
}

// noNewline is the line a unified diff writes after a last line that
// has no line break, which git apply and patch read.
const noNewline = `\ No newline at end of file`

// fileDiff is the unified diff of a file's edit. A last line without a
// line break is followed by noNewline; a context line that ends one
// side's file without a break and the other's with one is written as
// removed and added, since the two lines differ.
func fileDiff(old, next []byte) string {
	oldNL := len(old) == 0 || old[len(old)-1] == '\n'
	newNL := len(next) == 0 || next[len(next)-1] == '\n'
	if oldNL && newNL {
		return linediff.Unified(old, next, linediff.Options{}).Text
	}
	a, b := slices.Clone(old), slices.Clone(next)
	if !oldNL {
		a = append(a, '\n')
	}
	if !newNL {
		b = append(b, '\n')
	}
	na, nb := len(splitText(a)), len(splitText(b))
	text := linediff.Unified(a, b, linediff.Options{}).Text
	if text == "" {
		// Only the final line break differs.
		last := splitText(a)[na-1]
		text = fmt.Sprintf("@@ -%d +%d @@\n-%s\n+%s\n", na, nb, last, last)
	}
	var out strings.Builder
	ai, bi := 0, 0
	for _, l := range strings.SplitAfter(text, "\n") {
		if l == "" {
			continue
		}
		if m := hunkHeader.FindStringSubmatch(l); m != nil {
			s1, _ := strconv.Atoi(m[1])
			s2, _ := strconv.Atoi(m[3])
			ai, bi = max(s1-1, 0), max(s2-1, 0)
			if m[2] == "0" {
				ai = s1
			}
			if m[4] == "0" {
				bi = s2
			}
			out.WriteString(l)
			continue
		}
		body := strings.TrimSuffix(l[1:], "\n")
		switch l[0] {
		case ' ':
			ai++
			bi++
			endA, endB := !oldNL && ai == na, !newNL && bi == nb
			switch {
			case endA && endB:
				out.WriteString(l + noNewline + "\n")
			case endA || endB:
				out.WriteString("-" + body + "\n")
				if endA {
					out.WriteString(noNewline + "\n")
				}
				out.WriteString("+" + body + "\n")
				if endB {
					out.WriteString(noNewline + "\n")
				}
			default:
				out.WriteString(l)
			}
		case '-':
			ai++
			out.WriteString(l)
			if !oldNL && ai == na {
				out.WriteString(noNewline + "\n")
			}
		case '+':
			bi++
			out.WriteString(l)
			if !newNL && bi == nb {
				out.WriteString(noNewline + "\n")
			}
		default:
			out.WriteString(l)
		}
	}
	return out.String()
}

// CodifyEnd is the line after the preview: what was written, and how to
// put the servers back for the findings left out.
func CodifyEnd(plan *CodifyPlan, wrote string, putBack string) string {
	var b strings.Builder
	edits := 0
	for _, f := range plan.Findings {
		if !f.Left {
			edits += len(f.Edits)
		}
	}
	if wrote != "" {
		fmt.Fprintf(&b, "%s (%d edits in %d files)\n", wrote, edits, len(plan.Files))
	}
	left := 0
	for _, f := range plan.Findings {
		if f.Left || f.NotPatched != "" {
			left++
		}
	}
	if left > 0 && putBack != "" {
		fmt.Fprintf(&b, "to put the servers back instead, for what the roles keep: %s\n", putBack)
	}
	return b.String()
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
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
		r := linediff.Unified(fe.Old, fe.New, linediff.Options{})
		b.WriteString(r.Text)
	}
	return b.String()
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

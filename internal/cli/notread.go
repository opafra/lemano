// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"io"

	"github.com/opafra/lemano/api/v1alpha1"
)

// notReadLine says what a kind could not read and what was kept in its
// place: "Cron /etc/crontab: not read (permission denied) since pass
// pass-...; 2 object(s) kept unchanged", or, for a file that was listed and
// not read, "File /etc/crontab: content not read (permission denied) since
// pass pass-...; its content fields are kept".
func notReadLine(n v1alpha1.SourceNotRead) string {
	switch n.Kept {
	case v1alpha1.KeptContent:
		return fmt.Sprintf("%s %s: content not read (permission denied) since pass %s; its content fields are kept",
			n.Kind, escapeControl(n.Source), n.PassID)
	case v1alpha1.KeptPackageCheck:
		return fmt.Sprintf("%s %s: not checked against its package (the check did not finish) since pass %s; whether it differs is kept",
			n.Kind, escapeControl(n.Source), n.PassID)
	}
	return fmt.Sprintf("%s %s: not read (permission denied) since pass %s; %d object(s) kept unchanged",
		n.Kind, escapeControl(n.Source), n.PassID, len(n.Objects))
}

// printNotRead writes, below the table of one target, each file or
// directory its latest generation could not read.
func printNotRead(out io.Writer, t v1alpha1.Target) {
	if t.Status == nil || t.Status.Coverage == nil {
		return
	}
	for _, n := range t.Status.Coverage.SourcesNotRead {
		_, _ = fmt.Fprintln(out, notReadLine(n))
	}
}

// printDiffNotRead writes the sources the newer generation of a diff
// could not read: the objects kept whole for each, and the files whose
// content fields are kept.
func printDiffNotRead(out io.Writer, d *v1alpha1.Diff) {
	var whole, content, unchecked []v1alpha1.SourceNotRead
	for _, n := range d.NotRead {
		switch n.Kept {
		case v1alpha1.KeptContent:
			content = append(content, n)
		case v1alpha1.KeptPackageCheck:
			unchecked = append(unchecked, n)
		default:
			whole = append(whole, n)
		}
	}
	if len(unchecked) > 0 {
		_, _ = fmt.Fprintf(out, "\nNot checked against their packages in generation %d (whether each differs from its package is kept from an earlier generation, not compared):\n", d.To)
		for _, n := range unchecked {
			_, _ = fmt.Fprintf(out, "  %s\n", notReadLine(n))
		}
	}
	if len(whole) > 0 {
		_, _ = fmt.Fprintf(out, "\nNot read in generation %d (objects kept from an earlier generation, not compared):\n", d.To)
		for _, n := range whole {
			_, _ = fmt.Fprintf(out, "  %s\n", notReadLine(n))
			for _, id := range n.Objects {
				_, _ = fmt.Fprintf(out, "    %s\n", escapeControl(id))
			}
		}
	}
	if len(content) > 0 {
		_, _ = fmt.Fprintf(out, "\nContent not read in generation %d (content fields kept from an earlier generation, not compared; mode, owner and size are):\n", d.To)
		for _, n := range content {
			_, _ = fmt.Fprintf(out, "  %s\n", notReadLine(n))
		}
	}
}

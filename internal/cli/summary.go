// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/api/v1alpha1"
)

// outputText and outputPrometheus are the formats only summary has
// besides json and yaml: its text for people, and the metrics.
const (
	outputText       = "text"
	outputPrometheus = "prometheus"
)

// summaryLines is about how many lines of changes the text shows for one
// target before it points to the diff.
const summaryLines = 10

// groupNames is how many identities the text names in a group of several
// objects.
const groupNames = 3

func (a *app) summaryCommand() *cobra.Command {
	var (
		req      v1alpha1.SummaryRequest
		output   string
		outFile  string
		detailed bool
	)
	cmd := &cobra.Command{
		Use:   "summary [NAME...] [-l SELECTOR] [--since DURATION|baseline] [-o text|json|yaml|prometheus] [--out FILE]",
		Short: "Show what changed on your servers, who did it, and what needs you",
		Long: `Show what changed on the targets in a period, who changed it, and what
needs attention, from what the store recorded. It reads the store only and
connects to no server: a scheduled job runs lemano discover, then lemano
summary.

The period is the last 24 hours, ending now. --since takes another Go
duration (48h, 168h), or baseline for each target's changes since its
accepted baseline (see lemano baseline).

The text starts with one line, for example:

  14 servers since yesterday 09:00: 2 changed, 1 not read, 11 unchanged.

When nothing needs attention, that line is the whole output, so the command
can sit in a shell's login file. Otherwise one block follows for each
target that needs attention: first those with an open condition (a changed
host key, a changed machine identity, an unfinished trial), then those not
read as expected (a pass overdue, a blind window open, the latest pass
unreachable, partial or failing to read a kind), then those that changed.
Changes are grouped by kind and cause: package operations by the log that
recorded them ("41 packages upgraded by apt (unattended-upgrade)"), other
objects by who changed them ("File /etc/hosts changed by alice (sudo)"),
or "(unknown)". Reverts and trials are named. Each block ends with the
commands to look closer or act. Unchanged targets are only counted.

-o json and -o yaml give everything the text shows, unchanged targets
included, under a versioned shape (formatVersion). -o prometheus gives
gauges per target in the Prometheus text format, for node_exporter's
textfile collector. A summary names objects, users and packages; it never
holds a file's content, a sealed value or a command line.

--out FILE writes the output to FILE instead of standard output, through a
temporary file in the same folder renamed over it, so a reader never sees
half a file. A new file gets the mode a shell redirect would give it (0666
less the umask); an existing file keeps its mode.

With --detailed-exitcode, the exit code is 8 when at least one target needs
attention (a condition, not read, or changed; a target without a baseline
does not), 0 otherwise; a failure keeps its own
code.`,
		Example: `  lemano summary
  lemano summary -l env=prod --since 168h
  lemano summary --since baseline
  lemano summary -o json --out /var/lib/lemano/summary.json
  lemano summary -o prometheus --out /var/lib/node_exporter/textfile/lemano.prom`,
		RunE: func(cmd *cobra.Command, args []string) error {
			switch output {
			case outputText, outputJSON, outputYAML, outputPrometheus:
			default:
				return usagef("invalid --output %q: want text, json, yaml or prometheus", output)
			}
			if len(args) > 0 && req.Selector != "" {
				return usagef("give target names or a selector (-l), not both")
			}
			if req.Since != v1alpha1.SinceBaseline {
				if d, err := time.ParseDuration(req.Since); err != nil || d <= 0 {
					return usagef("invalid --since %q: want a positive Go duration such as 24h or 168h, or %s", req.Since, v1alpha1.SinceBaseline)
				}
			}
			if len(args) > 0 {
				req.Names = args
			}
			c, err := a.getClient()
			if err != nil {
				return err
			}
			s, err := c.Summary(cmd.Context(), req)
			if err != nil {
				return err
			}
			var buf bytes.Buffer
			switch output {
			case outputText:
				printSummary(&buf, s)
			case outputPrometheus:
				printPrometheus(&buf, s)
			default:
				if err := printObject(&buf, output, s); err != nil {
					return err
				}
			}
			if outFile != "" {
				err = writeFileAtomic(outFile, buf.Bytes())
			} else {
				_, err = cmd.OutOrStdout().Write(buf.Bytes())
			}
			if err != nil {
				return err
			}
			if detailed && needsAttention(s) {
				return &exitError{code: ExitChanged}
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVarP(&req.Selector, "selector", "l", "", "label selector: key=value pairs separated by commas, all of which must match")
	f.StringVar(&req.Since, "since", "24h", "the period: a Go duration ending now, or baseline for the changes since each target's baseline")
	f.StringVarP(&output, "output", "o", outputText, "output format: text, json, yaml or prometheus")
	f.StringVar(&outFile, "out", "", "write the output to this file, replaced atomically, instead of standard output")
	f.BoolVar(&detailed, "detailed-exitcode", false, "exit 8 when at least one target needs attention (a failure still exits with its own code)")
	return cmd
}

// needsAttention reports whether a target of the summary needs attention:
// it has a condition, was not read, or changed. A target without a
// baseline does not: there is nothing to compare it with yet.
func needsAttention(s *v1alpha1.Summary) bool {
	for _, t := range s.Targets {
		switch t.State {
		case v1alpha1.SummaryAttention, v1alpha1.SummaryNotRead, v1alpha1.SummaryChanged:
			return true
		}
	}
	return false
}

// printSummary writes the text of a summary: the headline, then a block
// per target that needs attention, in the order of the states, then one
// line naming the targets without a baseline. Unchanged targets are only
// counted in the headline.
func printSummary(w io.Writer, s *v1alpha1.Summary) {
	_, _ = fmt.Fprintln(w, s.Headline)
	for _, state := range []string{v1alpha1.SummaryAttention, v1alpha1.SummaryNotRead, v1alpha1.SummaryChanged} {
		for _, t := range s.Targets {
			if t.State == state {
				_, _ = fmt.Fprintln(w)
				printTargetSummary(w, s, t)
			}
		}
	}
	var none []string
	for _, t := range s.Targets {
		if t.State == v1alpha1.SummaryNoBaseline {
			none = append(none, t.Name)
		}
	}
	if len(none) > 0 {
		_, _ = fmt.Fprintf(w, "\nno baseline: %s (lemano baseline NAME)\n", strings.Join(none, ", "))
	}
	// The notes of the targets that have no block of their own.
	var notes []string
	for _, t := range s.Targets {
		if t.State == v1alpha1.SummaryUnchanged || t.State == v1alpha1.SummaryNoBaseline {
			if s := firstCheckText(t.FirstPackageCheck); s != "" {
				notes = append(notes, t.Name+": "+s)
			}
			for _, n := range t.Notes {
				notes = append(notes, t.Name+": "+n)
			}
		}
	}
	if len(notes) > 0 {
		_, _ = fmt.Fprintf(w, "\nnotes:\n  %s\n", strings.Join(notes, "\n  "))
	}
}

// firstCheckShown is how many paths of each list the line of a first
// package check names; the rest are counted.
const firstCheckShown = 5

// firstCheckText says what a target's first full package check found, in
// one line, or "" when there is nothing to say: "first full package
// check: 2 package files differ from their package (a, b); 1 missing
// (c)".
func firstCheckText(f *v1alpha1.FirstPackageCheck) string {
	if f == nil || len(f.Differ)+len(f.Missing) == 0 {
		return ""
	}
	list := func(paths []string) string {
		shown := paths[:min(len(paths), firstCheckShown)]
		s := strings.Join(shown, ", ")
		if n := len(paths) - len(shown); n > 0 {
			s += fmt.Sprintf(" and %d more", n)
		}
		return s
	}
	var parts []string
	if n := len(f.Differ); n > 0 {
		parts = append(parts, fmt.Sprintf("%s differ from their package (%s)", plural(n, "package file", "package files"), list(f.Differ)))
	}
	if n := len(f.Missing); n > 0 {
		parts = append(parts, fmt.Sprintf("%d missing (%s)", n, list(f.Missing)))
	}
	return "first full package check: " + strings.Join(parts, "; ")
}

// printTargetSummary writes one target's block.
func printTargetSummary(w io.Writer, s *v1alpha1.Summary, t v1alpha1.TargetSummary) {
	_, _ = fmt.Fprintf(w, "%s: %s\n", t.Name, summaryStateText(s, t))
	line := func(format string, args ...any) {
		_, _ = fmt.Fprintf(w, "  "+format+"\n", args...)
	}
	for _, c := range t.Conditions {
		// The whole message: it names the exact command (the fingerprint
		// to pin, a jump host, the trial), where the next line can only
		// give the command of the condition's type.
		line("%s for %s: %s", c.Type, summaryAge(c.LastTransitionTime, s.Until), c.Message)
	}
	for _, r := range t.NotRead {
		line("%s", notReadText(r, s.Until))
	}
	if t.To == nil {
		line("no generation yet")
	}
	var changes []string
	for _, g := range t.Generations {
		if g.Trigger == "revert" || g.Trigger == "trial" {
			changes = append(changes, fmt.Sprintf("generation %d: %s", g.Seq, g.Summary))
		}
	}
	for _, r := range t.Runs {
		changes = append(changes, r.Summary)
	}
	if len(t.Facts) > 0 {
		changes = append(changes, "facts changed: "+strings.Join(t.Facts, ", "))
	}
	for _, k := range t.Kinds {
		changes = append(changes, fmt.Sprintf("%s: %s -> %s", k.Kind, v1alpha1.KindStateText(k.From), v1alpha1.KindStateText(k.To)))
	}
	room := max(summaryLines-len(changes), 1)
	shown := t.Groups
	if len(shown) > room {
		shown = shown[:room-1]
	}
	for _, g := range shown {
		line("%s", groupText(g))
	}
	if rest := t.Groups[len(shown):]; len(rest) > 0 {
		n := 0
		for _, g := range rest {
			n += g.Count
		}
		more := fmt.Sprintf("and %d more", n)
		if t.From != nil && t.To != nil {
			more += fmt.Sprintf(": lemano diff %s %d %d", t.Name, *t.From, *t.To)
		}
		line("%s", more)
	}
	for _, c := range changes {
		line("%s", c)
	}
	if s := firstCheckText(t.FirstPackageCheck); s != "" {
		line("%s", s)
	}
	for _, n := range t.Notes {
		line("note: %s", n)
	}
	for _, a := range t.Actions {
		line("next: %s", a)
	}
}

// summaryStateText says a target's state after its name: "changed,
// generation 12 -> 15".
func summaryStateText(s *v1alpha1.Summary, t v1alpha1.TargetSummary) string {
	switch t.State {
	case v1alpha1.SummaryAttention:
		return "needs attention"
	case v1alpha1.SummaryNotRead:
		return "not read"
	case v1alpha1.SummaryNoBaseline:
		return "no baseline; accept one to compare with"
	}
	if t.From == nil || t.To == nil {
		return "changed"
	}
	switch {
	case s.Baseline:
		return fmt.Sprintf("changed since its baseline, generation %d -> %d", *t.From, *t.To)
	case t.FirstDiscovery && *t.To == 0:
		return "first discovered, generation 0"
	case t.FirstDiscovery:
		return fmt.Sprintf("first discovered, generation 0 -> %d", *t.To)
	}
	return fmt.Sprintf("changed, generation %d -> %d", *t.From, *t.To)
}

// summaryAge is age for the summary's sentences: under a minute it says
// so, since "unreachable for 0s" reads as if nothing had happened.
func summaryAge(t, now time.Time) string {
	if d := now.Sub(t); !t.IsZero() && d < time.Minute {
		return "under a minute"
	}
	return age(t, now)
}

// notReadText says why a target was not seen as expected, how long ago
// from now.
func notReadText(r v1alpha1.SummaryNotReadReason, now time.Time) string {
	ago := summaryAge(r.Since, now)
	switch r.Reason {
	case v1alpha1.NotReadOverdue:
		return "next pass overdue by " + ago
	case v1alpha1.NotReadBlindWindow:
		return "not seen for " + ago + " (blind window open)"
	case v1alpha1.NotReadUnreachable:
		return fmt.Sprintf("unreachable for %s (%s)", ago, plural(r.Passes, "pass", "passes"))
	case v1alpha1.NotReadPartial:
		return "the latest pass, " + ago + " ago, could not read everything"
	case v1alpha1.NotReadKindsFailed:
		return "the latest pass could not read: " + strings.Join(r.Kinds, ", ")
	}
	return r.Reason + " for " + ago
}

// groupText says a change group in one line: "41 packages upgraded by
// apt (unattended-upgrade): bash, curl, libc6 and 38 more", "File
// /etc/hosts changed (unknown)".
func groupText(g v1alpha1.ChangeGroup) string {
	verb := g.Change
	if a := g.Attribution; g.Kind == "Package" && a.Confidence == v1alpha1.ConfidencePackage && a.Action != "" {
		verb = pastTense(a.Action)
	}
	if g.Count == 1 && len(g.Objects) == 1 {
		return g.Kind + " " + identityOf(g.Objects[0]) + " " + verb + causeText(g.Attribution)
	}
	s := fmt.Sprintf("%d %s %s%s", g.Count, kindNoun(g.Kind), verb, causeText(g.Attribution))
	var names []string
	for _, id := range g.Objects[:min(groupNames, len(g.Objects))] {
		names = append(names, identityOf(id))
	}
	s += ": " + strings.Join(names, ", ")
	if n := g.Count - len(names); n > 0 {
		s += fmt.Sprintf(" and %d more", n)
	}
	return s
}

// causeText says who made a group's changes, after its verb: " by apt
// (unattended-upgrade)", " by alice (sudo)", " (unknown)".
func causeText(a v1alpha1.GroupAttribution) string {
	switch a.Confidence {
	case v1alpha1.ConfidencePackage:
		who := cmp.Or(a.User, a.Source, "a package manager")
		detail := path.Base(a.Program)
		if a.Program == "" || detail == who {
			detail = ""
			if a.User != "" {
				detail = a.Source
			}
		}
		if detail == "" {
			return " by " + who
		}
		return " by " + who + " (" + detail + ")"
	case v1alpha1.ConfidenceEvidence:
		return " by " + cmp.Or(a.User, "an unknown user") + " (" + a.Source + ")"
	case v1alpha1.ConfidenceRun:
		s := " by " + a.Source + " run " + a.Run
		if a.Note != "" {
			s += " (" + a.Note + ")"
		}
		return s
	case v1alpha1.ConfidenceLemano:
		what := "a revert"
		if a.Source == "trial" {
			what = "a trial"
		}
		if a.Generation != nil {
			return fmt.Sprintf(" by %s (generation %d)", what, *a.Generation)
		}
		return " by " + what
	}
	return " (unknown)"
}

// identityOf returns an object's identity without its kind:
// "/etc/hosts" for "File//etc/hosts".
func identityOf(id string) string {
	if _, rest, ok := strings.Cut(id, "/"); ok {
		return rest
	}
	return id
}

// kindNoun names several objects of a kind, as people call them.
func kindNoun(kind string) string {
	switch kind {
	case "Package":
		return "packages"
	case "File":
		return "files"
	case "Service":
		return "services"
	case "User":
		return "users"
	case "Group":
		return "groups"
	case "SshAuthorizedKey":
		return "authorized keys"
	case "SudoRule":
		return "sudo rules"
	case "Cron":
		return "cron jobs"
	case "FirewallRule":
		return "firewall rules"
	case "Sysctl":
		return "kernel parameters"
	case "Mount":
		return "mounts"
	}
	return kind + " objects"
}

// pastTense says what a package operation did: "upgraded" for upgrade.
func pastTense(action string) string {
	switch action {
	case "upgrade", "downgrade", "remove", "purge", "obsolete":
		return action + "d"
	case "install", "reinstall":
		return action + "ed"
	case "reason-change":
		return "marked"
	}
	return action
}

// plural writes a count and its noun: "1 pass", "4 passes".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

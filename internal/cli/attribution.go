// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
)

// printAttribution writes what the host's logs recorded about the
// changes, one object after the other, its evidence below it, oldest
// first:
//
//	Attribution:
//	  File//etc/app.conf: evidence (pass-...)
//	    2026-10-26T12:05:00Z  sudo  alice as root ran /usr/bin/sed (command (sensitive value))
func printAttribution(out io.Writer, list []v1alpha1.Attribution) {
	if len(list) == 0 {
		return
	}
	_, _ = fmt.Fprintln(out, "\nAttribution:")
	for _, a := range list {
		_, _ = fmt.Fprintf(out, "  %s: %s (%s)\n", a.ID, a.Confidence, a.DetectedBy)
		if r := a.Run; r != nil {
			s := r.Tool + " run " + cmp.Or(r.Title, r.ID)
			if len(r.Notes) > 0 {
				s += ": " + strings.Join(quoted(r.Notes), ", ")
			}
			_, _ = fmt.Fprintf(out, "    %s\n", s)
		}
		for _, e := range a.Evidence {
			_, _ = fmt.Fprintf(out, "    %s  %s  %s\n", e.At.UTC().Format(time.RFC3339), e.Source, evidenceText(e))
		}
	}
}

// quoted returns each note in double quotes, with what could break the
// line escaped.
func quoted(notes []string) []string {
	out := make([]string, len(notes))
	for i, n := range notes {
		out[i] = strconv.Quote(n)
	}
	return out
}

// evidenceText says what one record shows, in a few words.
func evidenceText(e v1alpha1.Evidence) string {
	who := e.User
	if who == "" && e.UID != nil {
		who = "uid " + strconv.FormatInt(*e.UID, 10)
	}
	var parts []string
	switch e.Source {
	case "sudo":
		parts = append(parts, orUnknown(who)+" as "+orUnknown(e.RunAs)+" ran "+e.Program)
	case "sshd":
		parts = append(parts, who+" logged in from "+e.From+" ("+strings.TrimSpace(e.Method+" "+e.Key)+")")
	case "auditd":
		s := orUnknown(who) + " ran " + orUnknown(e.Program)
		if e.Rule != "" {
			s += " (audit rule " + e.Rule + ")"
		}
		parts = append(parts, s)
	default:
		s := e.Action + " " + e.Package
		if e.Version != "" {
			s += " " + e.Version
		}
		if who != "" {
			s += " by " + who
		}
		if e.Program != "" {
			s += " with " + e.Program
		}
		parts = append(parts, s)
	}
	// A command line is never shown, nor the keyed hash that stands for
	// it. The record names it as sensitive; one that still carries the
	// hash (an older server, a client built on the raw record) is hidden
	// the same way.
	if e.Command != "" || slices.Contains(e.Sensitive, "command") {
		parts = append(parts, "(command "+sensitiveText+")")
	}
	return strings.Join(parts, " ")
}

func orUnknown(s string) string {
	if s == "" {
		return "(unknown)"
	}
	return s
}

// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"cmp"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
	"github.com/opafra/lemano/internal/cli/style"
)

// printAttribution says, for each object a diff lists, who changed it, in
// the words of the summary and with what the host logged below it:
//
//	Attribution:
//	  File /etc/app.conf: changed by alice (sudo) at 12:05:00
//	    sudo /usr/bin/sed -i s/off/on/ /etc/app.conf
//	    alice logged in from 172.18.0.1 (publickey SHA256:abc)
//	  File /etc/hosts: no record of who changed it
//
// The verb is the diff's own: added, changed or removed. Times are the
// host's, in UTC; the date is added when the lines are not all of one day.
func printAttribution(out io.Writer, list []v1alpha1.Attribution, d v1alpha1.ObjectDiff) {
	if len(list) == 0 {
		return
	}
	verbs := map[string]string{}
	for _, id := range d.Added {
		verbs[id] = "added"
	}
	for _, id := range d.Removed {
		verbs[id] = "removed"
	}
	for _, id := range d.Changed {
		verbs[id] = "changed"
	}
	lines := make([]attributionLine, len(list))
	same := true
	for i, a := range list {
		lines[i] = describeAttribution(a, verbs[a.ID])
		if !lines[i].at.IsZero() && !lines[0].at.IsZero() && !sameDay(lines[i].at, lines[0].at) {
			same = false
		}
	}
	layout := "15:04:05"
	if !same {
		layout = "2006-01-02 15:04:05"
	}
	st := styleOf(out)
	_, _ = fmt.Fprintln(out, "\n"+st.Bold("Attribution:"))
	for _, l := range lines {
		head := boldWho(st, l.head)
		if !l.at.IsZero() {
			head += " at " + l.at.UTC().Format(layout)
		}
		_, _ = fmt.Fprintf(out, "  %s\n", head)
		for _, d := range l.details {
			_, _ = fmt.Fprintf(out, "    %s\n", d)
		}
	}
}

// boldWho makes the name after " by " bold, up to the detail in
// parentheses.
func boldWho(st style.Style, head string) string {
	before, rest, ok := strings.Cut(head, " by ")
	if !ok {
		return head
	}
	who, detail, _ := strings.Cut(rest, " (")
	if detail != "" {
		detail = " (" + detail
	}
	return before + " by " + st.Bold(who) + detail
}

func sameDay(a, b time.Time) bool {
	y1, m1, d1 := a.UTC().Date()
	y2, m2, d2 := b.UTC().Date()
	return y1 == y2 && m1 == m2 && d1 == d2
}

// attributionLine is one object's line and what stands below it.
type attributionLine struct {
	head    string
	at      time.Time
	details []string
}

// describeAttribution says who changed one object, in the summary's
// words (causeText), and lists what the logs hold below it.
func describeAttribution(a v1alpha1.Attribution, verb string) attributionLine {
	kind, id, _ := strings.Cut(a.ID, "/")
	name := escapeControl(kind + " " + id)
	if verb == "" {
		verb = "changed"
	}
	if r := a.Run; r != nil {
		l := attributionLine{head: name + ": " + verb + causeText(v1alpha1.GroupAttribution{
			Confidence: v1alpha1.ConfidenceRun, Source: r.Tool, Run: escapeControl(cmp.Or(r.Title, r.ID)),
		})}
		for _, n := range r.Notes {
			l.details = append(l.details, "task "+escapeControl(strconv.Quote(n)))
		}
		return l
	}
	cause, ok := a.Cause()
	if !ok {
		if a.Confidence == v1alpha1.ConfidenceUnknown || len(a.Evidence) == 0 {
			return attributionLine{head: name + ": no record of who changed it"}
		}
	}
	ga := v1alpha1.GroupAttribution{
		Confidence: a.Confidence, Source: cause.Source, User: escapeControl(cause.User),
		Program: cause.Program, Action: cause.Action,
	}
	l := attributionLine{head: name + ": " + changeVerb(kind, verb, ga) + causeText(ga), at: cause.At}
	for _, e := range a.Evidence {
		if s := evidenceDetail(e); s != "" {
			l.details = append(l.details, s)
		}
	}
	return l
}

// evidenceDetail says what one record shows below the object's line: the
// sudo command, when it may be shown, how a user came in, a system call
// that was audited. A package operation is said by the line itself.
func evidenceDetail(e v1alpha1.Evidence) string {
	switch e.Source {
	case "sudo":
		if e.CommandLine == "" {
			return ""
		}
		s := "sudo "
		if e.RunAs != "" && e.RunAs != "root" {
			s += "-u " + e.RunAs + " "
		}
		return escapeControl(s + e.CommandLine)
	case "sshd":
		return escapeControl(e.User + " logged in from " + e.From + " (" + strings.TrimSpace(e.Method+" "+e.Key) + ")")
	case "auditd":
		s := "audited: " + cmp.Or(e.Program, "a program") + " touched it"
		if e.Rule != "" {
			s += " (audit rule " + e.Rule + ")"
		}
		return escapeControl(s)
	}
	return ""
}

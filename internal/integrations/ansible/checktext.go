// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package ansible

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/opafra/lemano/api/v1alpha1"
)

// stateWords are the states as the text output names them.
var stateWords = map[string]string{
	StateInSync: "in sync", StateDrifted: "drifted", StateMissing: "missing", StateForgotten: "forgotten",
}

// CheckText is a check's report for people: per host a headline with the
// counts and coverage, then each object that is not in sync, then the
// tasks not tracked and what was left out, by reason; then each role's
// coverage.
func CheckText(playbooks []string, selection string, hosts []HostCheck, roles []RoleCoverage, notRead []string, unsafe []ScanFinding, warnings []string) string {
	var b strings.Builder
	switch {
	case selection != "":
		fmt.Fprintf(&b, "forgotten: not listed, %s; coverage not computed\n", SelectionText(selection))
	case len(playbooks) > 0 && len(hosts) > 0:
		names := make([]string, len(playbooks))
		for i, p := range playbooks {
			names[i] = path.Base(p)
		}
		fmt.Fprintf(&b, "forgotten: managed by none of %s\n", strings.Join(names, ", "))
	}
	for _, w := range warnings {
		fmt.Fprintf(&b, "warning: %s\n", w)
	}
	for _, f := range unsafe {
		fmt.Fprintf(&b, "warning: ran with --allow-unsafe-tasks: %s: task %q (%s)\n", f.Path, f.Name, f.Action)
	}
	for _, h := range hosts {
		fmt.Fprintf(&b, "%s: %d in sync, %d drifted, %d missing, %d forgotten, %d not tracked (coverage %s)\n",
			h.Host, h.Counts.InSync, h.Counts.Drifted, h.Counts.Missing, h.Counts.Forgotten, h.Counts.NotTracked, coverageText(h))
		for _, o := range h.Objects {
			if o.State == StateInSync {
				continue
			}
			fmt.Fprintf(&b, "  %-9s %s", stateWords[o.State], o.ID)
			if o.Part {
				b.WriteString(" (managed in part)")
			}
			if o.Task != nil {
				fmt.Fprintf(&b, "  %s", taskText(*o.Task))
			} else if o.Reason != "" {
				fmt.Fprintf(&b, "  %s", o.Reason)
			}
			if s := attributionText(o.Attribution); s != "" {
				fmt.Fprintf(&b, "  %s", s)
			}
			b.WriteString("\n")
			for _, s := range fieldsText(o.Fields) {
				fmt.Fprintf(&b, "      %s\n", s)
			}
			if o.NotShown != "" {
				fmt.Fprintf(&b, "      %s\n", o.NotShown)
			}
			for _, l := range strings.Split(strings.TrimSuffix(o.Diff, "\n"), "\n") {
				if l != "" {
					fmt.Fprintf(&b, "      %s\n", l)
				}
			}
		}
		for _, f := range h.Folders {
			fmt.Fprintf(&b, "  %-9s %s/  %s, %s, all owned by no package\n", stateWords[StateForgotten], f.Path, plural(f.Files, "file"), sizeText(f.Size))
		}
		if len(h.NotTracked) > 0 {
			b.WriteString("  not tracked:\n")
			for _, t := range h.NotTracked {
				fmt.Fprintf(&b, "    %s: %s\n", taskText(t), t.Why)
			}
		}
		if len(h.NotListed) > 0 {
			var parts []string
			for _, n := range h.NotListed {
				parts = append(parts, fmt.Sprintf("%d %s (%s)", n.Count, n.Kind, n.Reason))
			}
			fmt.Fprintf(&b, "  not listed: %s\n", strings.Join(parts, ", "))
		}
	}
	for _, s := range notRead {
		fmt.Fprintf(&b, "%s\n", s)
	}
	for _, r := range roles {
		name := r.Role
		if name == "" {
			name = "(plays' own tasks)"
		}
		fmt.Fprintf(&b, "role %s: %d of %d tasks map to objects (%d%%)\n", name, r.Mapped, r.Tasks, r.Coverage)
		for _, t := range r.NotTracked {
			fmt.Fprintf(&b, "  not tracked: %s: %s\n", taskText(t), t.Why)
		}
	}
	return b.String()
}

func coverageText(h HostCheck) string {
	if h.Coverage == nil {
		return "n/a"
	}
	return fmt.Sprintf("%d%%", *h.Coverage)
}

func taskText(t TaskRef) string {
	s := ""
	if t.Role != "" {
		s = "role " + t.Role + ", "
	}
	s += fmt.Sprintf("task %q", t.Name)
	if t.Path != "" {
		s += " (" + t.Path + ")"
	}
	return s
}

// attributionText says who changed an object since the baseline, from
// the newest record of the host's logs.
func attributionText(a *v1alpha1.Attribution) string {
	if a == nil {
		return ""
	}
	if a.Run != nil {
		return "changed by a recorded run"
	}
	if len(a.Evidence) == 0 {
		return "changed since the baseline, by an unknown hand"
	}
	e := a.Evidence[len(a.Evidence)-1]
	who := e.User
	if who == "" {
		who = "an unknown user"
	}
	return fmt.Sprintf("changed by %s %s (%s)", who, ago(e.At), e.Source)
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "under a minute ago"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d hours ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

// contentFields are the fields that stand for a file's content, as keyed
// hashes: the text says once that the content changed.
var contentFields = []string{"/status/content/ref", "/status/contentHash", "/status/sha256Mac"}

func fieldsText(fs []v1alpha1.FieldChange) []string {
	var out []string
	content := false
	for _, f := range fs {
		if slices.Contains(contentFields, f.Path) {
			if !content {
				out = append(out, "~ content changed")
				content = true
			}
			continue
		}
		out = append(out, fieldText(f))
	}
	return out
}

func fieldText(f v1alpha1.FieldChange) string {
	if f.Sensitive {
		return "~ " + f.Path + ": (sensitive value)"
	}
	switch f.Op {
	case v1alpha1.FieldAdd:
		return "+ " + f.Path + ": " + string(f.To)
	case v1alpha1.FieldRemove:
		return "- " + f.Path + ": " + string(f.From)
	}
	return "~ " + f.Path + ": " + string(f.From) + " -> " + string(f.To)
}

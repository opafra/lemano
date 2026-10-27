// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/opafra/lemano/api/v1alpha1"
)

// metric is one gauge of a summary in the Prometheus text format: its
// samples, one per target, are written together after its HELP and TYPE
// lines.
type metric struct {
	name, help string
	// samples returns the samples of one target: label pairs (beyond
	// target) and the value, or none when the target has no value.
	samples func(t v1alpha1.TargetSummary) []sample
}

type sample struct {
	labels []string // name, value, name, value...
	value  string
}

func one(v string) []sample { return []sample{{value: v}} }

func boolValue(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// summaryMetrics are the gauges -o prometheus writes.
var summaryMetrics = []metric{
	{
		name: "lemano_last_complete_pass_timestamp_seconds",
		help: "When the latest discovery pass that read the whole target started, in seconds since the Unix epoch.",
		samples: func(t v1alpha1.TargetSummary) []sample {
			if t.LastCompletePass == nil {
				return nil
			}
			return one(strconv.FormatFloat(float64(t.LastCompletePass.UnixMilli())/1000, 'f', -1, 64))
		},
	},
	{
		name: "lemano_pass_overdue",
		help: "1 when the target's next discovery pass is due and has not run, else 0.",
		samples: func(t v1alpha1.TargetSummary) []sample {
			return one(boolValue(t.Overdue))
		},
	},
	{
		name: "lemano_objects_changed",
		help: "Objects added, removed or changed on the target in the summary's period.",
		samples: func(t v1alpha1.TargetSummary) []sample {
			return one(strconv.Itoa(t.ObjectsChanged))
		},
	},
	{
		name: "lemano_objects_changed_since_baseline",
		help: "Objects of the target's latest generation not in sync with its baseline; absent without a baseline.",
		samples: func(t v1alpha1.TargetSummary) []sample {
			if t.ObjectsChangedSinceBaseline == nil {
				return nil
			}
			return one(strconv.Itoa(*t.ObjectsChangedSinceBaseline))
		},
	},
	{
		name: "lemano_kinds_not_read",
		help: "Kinds the target's latest generation did not read: failed, skipped because they need root, or not supported.",
		samples: func(t v1alpha1.TargetSummary) []sample {
			return one(strconv.Itoa(t.KindsNotRead))
		},
	},
	{
		name: "lemano_condition",
		help: "1 for each open condition of the target, by its type.",
		samples: func(t v1alpha1.TargetSummary) []sample {
			var out []sample
			for _, c := range t.Conditions {
				out = append(out, sample{labels: []string{"condition", c.Type}, value: "1"})
			}
			return out
		},
	},
}

// printPrometheus writes a summary's gauges in the Prometheus text
// exposition format, without timestamps, as node_exporter's textfile
// collector reads it.
func printPrometheus(w io.Writer, s *v1alpha1.Summary) {
	for _, m := range summaryMetrics {
		_, _ = fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n", m.name, escapeHelp(m.help), m.name)
		for _, t := range s.Targets {
			for _, x := range m.samples(t) {
				labels := `target="` + escapeLabel(t.Name) + `"`
				for i := 0; i+1 < len(x.labels); i += 2 {
					labels += `,` + x.labels[i] + `="` + escapeLabel(x.labels[i+1]) + `"`
				}
				_, _ = fmt.Fprintf(w, "%s{%s} %s\n", m.name, labels, x.value)
			}
		}
	}
}

// escapeLabel escapes a label value as the text format requires: a
// backslash, a double quote and a line feed.
func escapeLabel(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s)
}

// escapeHelp escapes a HELP text: a backslash and a line feed.
func escapeHelp(s string) string {
	return strings.NewReplacer(`\`, `\\`, "\n", `\n`).Replace(s)
}

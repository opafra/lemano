// SPDX-FileCopyrightText: The Lemano Authors
// SPDX-License-Identifier: AGPL-3.0-only

package cli

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/opafra/lemano/internal/cli/style"
	"github.com/opafra/lemano/internal/encode"
)

// Output formats for -o.
const (
	outputTable = ""
	outputJSON  = "json"
	outputYAML  = "yaml"
)

// addOutputFlag adds -o to a command.
func addOutputFlag(cmd *cobra.Command, p *string) {
	cmd.Flags().StringVarP(p, "output", "o", outputTable, "output format: json or yaml (default: a table for people)")
}

func checkOutput(format string) error {
	switch format {
	case outputTable, outputJSON, outputYAML:
		return nil
	}
	return usagef("invalid --output %q: want json or yaml", format)
}

// printObject writes v as JSON or YAML (see [encode.Object]).
func printObject(w io.Writer, format string, v any) error {
	return encode.Object(w, format, v)
}

// Column padding of a table: a column is at least columnMin wide and is
// followed by columnGap spaces.
const (
	columnMin = 6
	columnGap = 3
)

// table writes aligned columns. A cell may hold colour codes: columns are
// padded by the width a cell shows, not by its length in bytes. The last
// cell of a row is not padded, and a column's width is that of the run of
// rows that have a cell after it.
type table struct {
	w    io.Writer
	rows [][]string
}

func newTable(w io.Writer, headers ...string) *table {
	t := &table{w: w}
	t.row(headers...)
	return t
}

func (t *table) row(cells ...string) {
	t.rows = append(t.rows, cells)
}

func (t *table) flush() error {
	// widths[i][c] is the width of column c in row i.
	widths := make([][]int, len(t.rows))
	for i, r := range t.rows {
		widths[i] = make([]int, len(r))
	}
	for c := 0; ; c++ {
		more := false
		for i := 0; i < len(t.rows); {
			if len(t.rows[i])-1 <= c {
				i++
				continue
			}
			more = true
			end, w := i, columnMin
			for ; end < len(t.rows) && len(t.rows[end])-1 > c; end++ {
				w = max(w, style.Width(t.rows[end][c])+columnGap)
			}
			for j := i; j < end; j++ {
				widths[j][c] = w
			}
			i = end
		}
		if !more {
			break
		}
	}
	var b strings.Builder
	for i, r := range t.rows {
		for c, cell := range r {
			b.WriteString(cell)
			if c < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i][c]-style.Width(cell)))
			}
		}
		b.WriteByte('\n')
	}
	t.rows = nil
	_, err := io.WriteString(t.w, b.String())
	return err
}

// age writes how long ago t was, in a short form (45s,
// 12m, 5h, 3d); "-" for the zero time.
func age(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < 2*time.Minute:
		return strconv.Itoa(int(d.Seconds())) + "s"
	case d < 2*time.Hour:
		return strconv.Itoa(int(d.Minutes())) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Hours())) + "h"
	default:
		return strconv.Itoa(int(d.Hours()/24)) + "d"
	}
}

// timestamp writes t in UTC, to the second.
func timestamp(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}

// orDash returns s, or "-" when it is empty.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// seqOrDash writes a generation number, or "-" for none.
func seqOrDash(p *int64) string {
	if p == nil {
		return "-"
	}
	return strconv.FormatInt(*p, 10)
}

// jsonText shows a JSON value for people: strings quoted, other values
// as JSON, and "(none)" for a missing value.
func jsonText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "(none)"
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strconv.Quote(s)
	}
	return string(raw)
}
